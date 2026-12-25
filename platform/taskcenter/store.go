package taskcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const taskColumns = `id, module, task_type, title, owner_id, owner_name, client_ip, status,
	total, done, stats, errors, error_total, message, cancel_reason,
	created_at, updated_at, started_at, finished_at, cancel_requested_at`

// queryer 同时适配 *sql.DB 与 *sql.Tx，让同一段查询既能单独执行也能放进事务。
type queryer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// store 是任务中心的 SQLite 持久化层。所有写操作在一个进程内互斥串行，
// 读-改-写（例如追加错误 JSON 与事件裁剪）都在事务里完成，避免并发覆盖。
// 它只使用标准库与 SQLite 方言 SQL，不引用应用内部包。
type store struct {
	db        *sql.DB
	mu        sync.Mutex
	maxErrors int
	maxEvents int
	retention time.Duration
	now       func() time.Time
}

func newStore(db *sql.DB, opt Options) *store {
	return &store{
		db:        db,
		maxErrors: opt.MaxErrors,
		maxEvents: opt.MaxEvents,
		retention: opt.Retention,
		now:       opt.Now,
	}
}

// create 在单个事务里完成过期历史清理、幂等命中、并发上限检查和新任务登记。
// 返回的 created=false 表示命中了已有幂等任务，调用方不应重复启动 worker。
func (s *store) create(ctx context.Context, req StartRequest, maxRunning int, now time.Time) (Snapshot, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, false, err
	}
	defer tx.Rollback()

	if _, err := s.purgeExpiredTx(ctx, tx, now.Add(-s.retention)); err != nil {
		return Snapshot{}, false, err
	}
	if req.IdempotencyKey != "" {
		snap, err := s.getByIdempotencyTx(ctx, tx, req.Module, req.OwnerID, req.IdempotencyKey)
		if err == nil {
			if err := tx.Commit(); err != nil {
				return Snapshot{}, false, err
			}
			return snap, false, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Snapshot{}, false, err
		}
	}
	var active int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM task_center_tasks WHERE status IN ('queued', 'running', 'cancel_requested')`,
	).Scan(&active); err != nil {
		return Snapshot{}, false, err
	}
	if active >= maxRunning {
		return Snapshot{}, false, ErrTooManyRunning
	}
	id, err := newID()
	if err != nil {
		return Snapshot{}, false, err
	}
	nowUnix := now.Unix()
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_center_tasks
		(id, module, task_type, title, owner_id, owner_name, client_ip, status,
		 total, done, stats, errors, error_total, idempotency_key,
		 message, cancel_reason, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, '[]', '[]', 0, ?, '', '', ?, ?)`,
		id, req.Module, req.Type, req.Title, req.OwnerID, req.OwnerName, req.ClientIP, string(StatusQueued),
		req.Total, req.IdempotencyKey, nowUnix, nowUnix,
	); err != nil {
		return Snapshot{}, false, fmt.Errorf("insert task: %w", err)
	}
	if err := s.insertEventTx(ctx, tx, id, EventCreated, "", "任务已创建", now); err != nil {
		return Snapshot{}, false, err
	}
	snap, err := s.getTx(ctx, tx, id)
	if err != nil {
		return Snapshot{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, false, err
	}
	return snap, true, nil
}

func (s *store) get(ctx context.Context, id string, ownerID int64, module string) (Snapshot, error) {
	query := `SELECT ` + taskColumns + ` FROM task_center_tasks WHERE id = ? AND owner_id = ?`
	args := []any{id, ownerID}
	if module != "" {
		query += ` AND module = ?`
		args = append(args, module)
	}
	snap, err := scanSnapshot(s.db.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return snap, err
}

func (s *store) getByID(ctx context.Context, id string) (Snapshot, error) {
	snap, err := scanSnapshot(s.db.QueryRowContext(ctx,
		`SELECT `+taskColumns+` FROM task_center_tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return snap, err
}

func (s *store) getTx(ctx context.Context, q queryer, id string) (Snapshot, error) {
	snap, err := scanSnapshot(q.QueryRowContext(ctx,
		`SELECT `+taskColumns+` FROM task_center_tasks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return snap, err
}

func (s *store) getByIdempotencyTx(ctx context.Context, q queryer, module string, ownerID int64, key string) (Snapshot, error) {
	snap, err := scanSnapshot(q.QueryRowContext(ctx,
		`SELECT `+taskColumns+` FROM task_center_tasks
		 WHERE module = ? AND owner_id = ? AND idempotency_key = ?`,
		module, ownerID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	return snap, err
}

func (s *store) list(ctx context.Context, f ListFilter, now time.Time) ([]Snapshot, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 列表读取前顺带清理过期历史，避免分页总数把已过期任务算进去。
	if _, err := s.purgeExpiredLocked(ctx, now.Add(-s.retention)); err != nil {
		return nil, 0, err
	}
	where := []string{"1=1"}
	args := make([]any, 0, 8)
	if f.OwnerID > 0 {
		where = append(where, "owner_id = ?")
		args = append(args, f.OwnerID)
	}
	if owner := strings.TrimSpace(f.OwnerName); owner != "" {
		where = append(where, `owner_name LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(owner)+"%")
	}
	if f.Module != "" {
		where = append(where, "module = ?")
		args = append(args, f.Module)
	}
	if f.Type != "" {
		where = append(where, "task_type = ?")
		args = append(args, f.Type)
	}
	if f.Status != "" {
		if !f.Status.Valid() {
			return nil, 0, fmt.Errorf("%w: 任务状态 %q 不合法", ErrInvalid, f.Status)
		}
		where = append(where, "status = ?")
		args = append(args, string(f.Status))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern := "%" + escapeLike(q) + "%"
		where = append(where,
			`(id LIKE ? ESCAPE '\' OR title LIKE ? ESCAPE '\' OR module LIKE ? ESCAPE '\' OR task_type LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern, pattern, pattern)
	}
	whereSQL := strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM task_center_tasks WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	query := `SELECT ` + taskColumns + ` FROM task_center_tasks WHERE ` + whereSQL +
		` ORDER BY created_at DESC, rowid DESC LIMIT ? OFFSET ?`
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]Snapshot, 0, limit)
	for rows.Next() {
		snap, err := scanSnapshot(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, snap)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

func (s *store) events(ctx context.Context, id string, ownerID int64) ([]Event, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM task_center_tasks WHERE id = ? AND owner_id = ?`, id, ownerID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.eventsByID(ctx, id)
}

// eventsAny 是管理员只读视图使用的事件查询：不校验 owner，只能用于读取，
// 取消/删除等写操作仍必须走带 ownerID 校验的方法。
func (s *store) eventsAny(ctx context.Context, id string) ([]Event, error) {
	var exists int
	err := s.db.QueryRowContext(ctx,
		`SELECT 1 FROM task_center_tasks WHERE id = ?`, id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.eventsByID(ctx, id)
}

func (s *store) eventsByID(ctx context.Context, id string) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, task_id, event_type, stage, message, created_at
		 FROM task_center_events WHERE task_id = ? ORDER BY id ASC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Event, 0, 16)
	for rows.Next() {
		var ev Event
		var created int64
		if err := rows.Scan(&ev.ID, &ev.TaskID, &ev.Type, &ev.Stage, &ev.Message, &created); err != nil {
			return nil, err
		}
		ev.CreatedAt = time.Unix(created, 0)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *store) progress(ctx context.Context, id string, done int, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT status, total FROM task_center_tasks WHERE id = ?`, id).Scan(&status, &total); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	st := Status(status)
	if !st.Valid() {
		return fmt.Errorf("任务状态 %q 不合法", status)
	}
	if st.Terminal() {
		return ErrFinished
	}
	if done < 0 {
		done = 0
	}
	if total > 0 && done > total {
		done = total
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE task_center_tasks SET done = ?, updated_at = ? WHERE id = ? AND status = ?`,
		done, now.Unix(), id, status); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) setStats(ctx context.Context, id string, stats []Stat, now time.Time) error {
	if stats == nil {
		stats = []Stat{}
	}
	raw, err := json.Marshal(stats)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM task_center_tasks WHERE id = ?`, id).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	st := Status(status)
	if st.Terminal() {
		return ErrFinished
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE task_center_tasks SET stats = ?, updated_at = ? WHERE id = ?`,
		string(raw), now.Unix(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) addError(ctx context.Context, id string, line int, message string, now time.Time) error {
	message = clipRunes(message, MaxErrorMessageRunes)
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status, errorsJSON string
	var errorTotal int
	if err := tx.QueryRowContext(ctx,
		`SELECT status, errors, error_total FROM task_center_tasks WHERE id = ?`, id,
	).Scan(&status, &errorsJSON, &errorTotal); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	st := Status(status)
	if st.Terminal() {
		return ErrFinished
	}
	entries, err := decodeErrors(errorsJSON)
	if err != nil {
		return err
	}
	errorTotal++
	if len(entries) < s.maxErrors {
		entries = append(entries, Entry{Line: line, Message: message})
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE task_center_tasks SET errors = ?, error_total = ?, updated_at = ? WHERE id = ?`,
		string(raw), errorTotal, now.Unix(), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) stage(ctx context.Context, id, stage, message string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM task_center_tasks WHERE id = ?`, id).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if Status(status).Terminal() {
		return ErrFinished
	}
	if err := s.insertEventTx(ctx, tx, id, EventStage, stage, message, now); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE task_center_tasks SET updated_at = ? WHERE id = ?`, now.Unix(), id); err != nil {
		return err
	}
	return tx.Commit()
}

// markRunning 把 queued 任务推进到 running 并写入 started 事件；重复调用
// （例如 Submit 同步标记与 worker 内标记并发）是幂等的。返回任务当前状态，
// 调用方据此决定是否还需要执行 run。
func (s *store) markRunning(ctx context.Context, id string, now time.Time) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var status string
	if err := tx.QueryRowContext(ctx, `SELECT status FROM task_center_tasks WHERE id = ?`, id).Scan(&status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	st := Status(status)
	if !st.Valid() {
		return "", fmt.Errorf("任务状态 %q 不合法", status)
	}
	if st != StatusQueued {
		return st, nil
	}
	nowUnix := now.Unix()
	if _, err := tx.ExecContext(ctx,
		`UPDATE task_center_tasks SET status = ?, started_at = ?, updated_at = ? WHERE id = ? AND status = ?`,
		string(StatusRunning), nowUnix, nowUnix, id, string(StatusQueued)); err != nil {
		return "", err
	}
	if err := s.insertEventTx(ctx, tx, id, EventStarted, "", "任务开始执行", now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return StatusRunning, nil
}

func (s *store) requestCancel(ctx context.Context, id string, ownerID int64, reason string, now time.Time) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()
	snap, err := s.getTx(ctx, tx, id)
	if err != nil {
		return Snapshot{}, err
	}
	if snap.OwnerID != ownerID {
		return Snapshot{}, ErrNotFound
	}
	if snap.Status.Terminal() {
		return Snapshot{}, ErrFinished
	}
	if snap.Status == StatusCancelRequested {
		return snap, nil
	}
	if !snap.Status.CanCancel() {
		return Snapshot{}, ErrNotCancellable
	}
	reason = clipRunes(strings.TrimSpace(reason), MaxEventMessageRunes)
	nowUnix := now.Unix()
	if _, err := tx.ExecContext(ctx, `UPDATE task_center_tasks
		SET status = ?, cancel_reason = ?, cancel_requested_at = ?, updated_at = ?,
		    message = ?
		WHERE id = ? AND status IN ('queued', 'running')`,
		string(StatusCancelRequested), reason, nowUnix, nowUnix, firstNonEmpty(reason, "用户请求取消任务"), id); err != nil {
		return Snapshot{}, err
	}
	if err := s.insertEventTx(ctx, tx, id, EventCancelRequested, "", firstNonEmpty(reason, "用户请求取消任务"), now); err != nil {
		return Snapshot{}, err
	}
	updated, err := s.getTx(ctx, tx, id)
	if err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return updated, nil
}

// finalize 把一个非终态任务落到指定终态。终态任务不会被覆盖；若并发下任务
// 已是终态，返回 ErrFinished 与当前快照。
func (s *store) finalize(ctx context.Context, id string, outcome Status, message string, now time.Time) (Snapshot, error) {
	if !outcome.Terminal() {
		return Snapshot{}, fmt.Errorf("%w: %s 不是终态", ErrInvalid, outcome)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Snapshot{}, err
	}
	defer tx.Rollback()
	var status, cancelReason, errorsJSON string
	var errorTotal int
	if err := tx.QueryRowContext(ctx,
		`SELECT status, cancel_reason, errors, error_total FROM task_center_tasks WHERE id = ?`, id,
	).Scan(&status, &cancelReason, &errorsJSON, &errorTotal); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Snapshot{}, ErrNotFound
		}
		return Snapshot{}, err
	}
	cur := Status(status)
	if cur.Terminal() {
		snap, err := s.getTx(ctx, tx, id)
		if err != nil {
			return Snapshot{}, err
		}
		return snap, ErrFinished
	}
	message = clipRunes(strings.TrimSpace(message), MaxErrorMessageRunes)
	if outcome == StatusSucceeded {
		message = ""
	}
	if outcome == StatusCancelled {
		if cancelReason != "" {
			message = firstNonEmpty(message, cancelReason)
		}
		message = firstNonEmpty(message, "任务已取消")
		message = clipRunes(message, MaxErrorMessageRunes)
	}
	if outcome == StatusInterrupted && message == "" {
		message = "任务已中断"
	}
	nowUnix := now.Unix()
	errorsValue := errorsJSON
	errorTotalValue := errorTotal
	if outcome == StatusFailed && message != "" {
		entries, err := decodeErrors(errorsJSON)
		if err != nil {
			return Snapshot{}, err
		}
		errorTotalValue++
		if len(entries) < s.maxErrors {
			entries = append(entries, Entry{Message: message})
		}
		raw, err := json.Marshal(entries)
		if err != nil {
			return Snapshot{}, err
		}
		errorsValue = string(raw)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE task_center_tasks
		SET status = ?, message = ?, errors = ?, error_total = ?,
		    updated_at = ?, finished_at = ?
		WHERE id = ? AND status = ?`,
		string(outcome), message, errorsValue, errorTotalValue, nowUnix, nowUnix, id, status); err != nil {
		return Snapshot{}, err
	}
	eventMsg := message
	switch outcome {
	case StatusSucceeded:
		eventMsg = "任务完成"
	case StatusCancelled:
		if eventMsg == "" {
			eventMsg = "任务已取消"
		}
	case StatusInterrupted:
		if eventMsg == "" {
			eventMsg = "任务已中断"
		}
	}
	if err := s.insertEventTx(ctx, tx, id, string(outcome), "", eventMsg, now); err != nil {
		return Snapshot{}, err
	}
	snap, err := s.getTx(ctx, tx, id)
	if err != nil {
		return Snapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// recoverInterrupted 把进程重启后遗留的所有非终态任务标记为 interrupted。
// 它不会重新执行任何任务，只更新状态并补一条 interrupted 事件。
func (s *store) recoverInterrupted(ctx context.Context, now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM task_center_tasks WHERE status IN ('queued', 'running', 'cancel_requested') ORDER BY rowid ASC`)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	const msg = "服务重启，任务已中断"
	nowUnix := now.Unix()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE task_center_tasks
			SET status = ?, message = ?, updated_at = ?, finished_at = ?
			WHERE id = ? AND status IN ('queued', 'running', 'cancel_requested')`,
			string(StatusInterrupted), msg, nowUnix, nowUnix, id); err != nil {
			return 0, err
		}
		if err := s.insertEventTx(ctx, tx, id, EventInterrupted, "", msg, now); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(ids), nil
}

func (s *store) purgeExpired(ctx context.Context, cutoff time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.purgeExpiredLocked(ctx, cutoff)
}

func (s *store) purgeExpiredLocked(ctx context.Context, cutoff time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n, err := s.purgeExpiredTx(ctx, tx, cutoff)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// purgeExpiredTx 删除超过保留期的终态任务。先删事件再删任务：即使调用方
// 没开启 foreign_keys pragma，也不会留下无主事件。
func (s *store) purgeExpiredTx(ctx context.Context, q queryer, cutoff time.Time) (int, error) {
	cutoffUnix := cutoff.Unix()
	rows, err := q.QueryContext(ctx,
		`SELECT id FROM task_center_tasks
		 WHERE status IN ('succeeded', 'failed', 'cancelled', 'interrupted') AND updated_at < ?`,
		cutoffUnix)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, id := range ids {
		if err := s.deleteTaskTx(ctx, q, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

func (s *store) delete(ctx context.Context, id string, ownerID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status string
	var owner int64
	if err := tx.QueryRowContext(ctx,
		`SELECT status, owner_id FROM task_center_tasks WHERE id = ?`, id).Scan(&status, &owner); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if owner != ownerID {
		return ErrNotFound
	}
	if !Status(status).Terminal() {
		return ErrActive
	}
	if err := s.deleteTaskTx(ctx, tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) deleteTaskTx(ctx context.Context, q queryer, id string) error {
	if _, err := q.ExecContext(ctx, `DELETE FROM task_center_events WHERE task_id = ?`, id); err != nil {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM task_center_tasks WHERE id = ?`, id)
	return err
}

func (s *store) insertEventTx(ctx context.Context, q queryer, taskID, eventType, stage, message string, now time.Time) error {
	stage = clipRunes(strings.TrimSpace(stage), MaxEventStageRunes)
	message = clipRunes(strings.TrimSpace(message), MaxEventMessageRunes)
	if _, err := q.ExecContext(ctx,
		`INSERT INTO task_center_events (task_id, event_type, stage, message, created_at) VALUES (?, ?, ?, ?, ?)`,
		taskID, eventType, stage, message, now.Unix()); err != nil {
		return err
	}
	// 只保留最近 maxEvents 条事件：历史阶段事件可以截断，但不允许无限增长。
	if _, err := q.ExecContext(ctx,
		`DELETE FROM task_center_events
		 WHERE task_id = ? AND id NOT IN (
		     SELECT id FROM task_center_events WHERE task_id = ? ORDER BY id DESC LIMIT ?
		 )`, taskID, taskID, s.maxEvents); err != nil {
		return err
	}
	return nil
}

func scanSnapshot(row interface{ Scan(...any) error }) (Snapshot, error) {
	var snap Snapshot
	var status, statsJSON, errorsJSON string
	var created, updated int64
	var started, finished, cancelReq sql.NullInt64
	if err := row.Scan(
		&snap.ID, &snap.Module, &snap.Type, &snap.Title,
		&snap.OwnerID, &snap.OwnerName, &snap.ClientIP, &status,
		&snap.Total, &snap.Done, &statsJSON, &errorsJSON, &snap.ErrorTotal,
		&snap.Message, &snap.CancelReason,
		&created, &updated, &started, &finished, &cancelReq,
	); err != nil {
		return Snapshot{}, err
	}
	snap.Status = Status(status)
	if !snap.Status.Valid() {
		return Snapshot{}, fmt.Errorf("任务状态 %q 不合法", status)
	}
	stats, err := decodeStats(statsJSON)
	if err != nil {
		return Snapshot{}, err
	}
	entries, err := decodeErrors(errorsJSON)
	if err != nil {
		return Snapshot{}, err
	}
	snap.Stats = stats
	snap.Errors = entries
	snap.CreatedAt = time.Unix(created, 0)
	snap.UpdatedAt = time.Unix(updated, 0)
	snap.StartedAt = nullTime(started)
	snap.FinishedAt = nullTime(finished)
	snap.CancelRequestedAt = nullTime(cancelReq)
	return snap, nil
}

func decodeStats(raw string) ([]Stat, error) {
	if strings.TrimSpace(raw) == "" {
		return []Stat{}, nil
	}
	var stats []Stat
	if err := json.Unmarshal([]byte(raw), &stats); err != nil {
		return nil, fmt.Errorf("decode task stats: %w", err)
	}
	if stats == nil {
		stats = []Stat{}
	}
	return stats, nil
}

func decodeErrors(raw string) ([]Entry, error) {
	if strings.TrimSpace(raw) == "" {
		return []Entry{}, nil
	}
	var entries []Entry
	if err := json.Unmarshal([]byte(raw), &entries); err != nil {
		return nil, fmt.Errorf("decode task errors: %w", err)
	}
	if entries == nil {
		entries = []Entry{}
	}
	return entries, nil
}

func nullTime(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0)
	return &t
}

func clipRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	count := 0
	for i := range s {
		if count == max-1 {
			return s[:i] + "…"
		}
		count++
	}
	return s
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
