package taskcenter

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Runner 是后台 worker 生命周期入口。*worker.Group 在结构上直接满足该接口，
// 任务中心不需要引用应用内部的 worker 包；Runner 返回 false 后调用方必须
// 拒绝任务，不能退化成裸 goroutine。
type Runner interface {
	Go(fn func(context.Context)) bool
}

// RunFunc 是任务的真实执行体。返回 nil 视为任务成功；返回非 nil 错误视为
// 任务失败并把错误写入任务错误明细；若 ctx 被用户取消或服务停止取消，
// 任务中心会按取消原因写入 cancelled 或 interrupted，而不是普通 failed。
type RunFunc func(ctx context.Context, h *Handle) error

// Manager 是任务执行中心的公共入口：负责创建、状态迁移、取消、历史查询与
// 中断恢复。它不做调度、重试和断点续跑；进程重启后的历史任务只读。
type Manager struct {
	store  *store
	runner Runner
	opts   Options
	now    func() time.Time

	mu      sync.Mutex
	cancels map[string]context.CancelCauseFunc
}

// New 创建任务中心。db 必须已经执行应用自己的 Goose migration；runner 为
// nil 时允许做只读查询，但 Submit 会返回 ErrStopped。
func New(db *sql.DB, runner Runner, opts Options) (*Manager, error) {
	if db == nil {
		return nil, errors.New("taskcenter: 数据库未初始化")
	}
	if opts.MaxRunning <= 0 {
		opts.MaxRunning = DefaultMaxRunning
	}
	if opts.MaxErrors <= 0 {
		opts.MaxErrors = DefaultMaxErrors
	}
	if opts.MaxEvents <= 0 {
		opts.MaxEvents = MaxEvents
	}
	if opts.Retention <= 0 {
		opts.Retention = DefaultRetention
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Manager{
		store:   newStore(db, opts),
		runner:  runner,
		opts:    opts,
		now:     opts.Now,
		cancels: make(map[string]context.CancelCauseFunc),
	}, nil
}

// Options 返回补齐默认值后的副本，供调用方诊断或测试断言。
func (m *Manager) Options() Options { return m.opts }

// Handle 是交给 RunFunc 的任务句柄，只允许更新当前任务的进度、统计、阶段
// 事件与逐条错误。终态之后调用会返回 ErrFinished，不会覆盖已落定的结果。
type Handle struct {
	m  *Manager
	id string
}

// ID 返回任务 ID。
func (h *Handle) ID() string { return h.id }

func opContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// Progress 更新已处理条数。total>0 时夹在 0..total 之间；total<=0 表示总量
// 未知，只保证不小于 0、允许累加。
func (h *Handle) Progress(done int) error {
	ctx, cancel := opContext()
	defer cancel()
	return h.m.store.progress(ctx, h.id, done, h.m.now())
}

// SetStats 整体替换统计项。业务每批处理完算一次新的统计值即可。
func (h *Handle) SetStats(stats []Stat) error {
	ctx, cancel := opContext()
	defer cancel()
	return h.m.store.setStats(ctx, h.id, stats, h.m.now())
}

// AddError 记录一条错误。超过 MaxErrors 后只累计 ErrorTotal，不再保存明细；
// 单条消息超过 MaxErrorMessageRunes 会被截断。
func (h *Handle) AddError(line int, message string) error {
	ctx, cancel := opContext()
	defer cancel()
	return h.m.store.addError(ctx, h.id, line, message, h.m.now())
}

// Stage 记录一条阶段事件并刷新任务更新时间。阶段事件数量受 MaxEvents 限制，
// 消息与阶段名都会被截断。
func (h *Handle) Stage(stage, message string) error {
	ctx, cancel := opContext()
	defer cancel()
	return h.m.store.stage(ctx, h.id, stage, message, h.m.now())
}

// Submit 登记任务并通过 Runner 启动执行体。它是唯一创建任务的入口：
//   - 带 IdempotencyKey 时，同一 Module + OwnerID + Key 命中已有任务，
//     返回现有快照与 created=false，不会重复执行；
//   - 同时处于非终态的任务数达到 MaxRunning 时返回 ErrTooManyRunning；
//   - Runner 已停止或 Runner.Go 返回 false 时，任务标记为 interrupted 并返回 ErrStopped；
//   - ctx 只用于提交阶段的数据库读写，不决定后台任务的生命周期。
func (m *Manager) Submit(ctx context.Context, req StartRequest, run RunFunc) (Snapshot, bool, error) {
	req, err := normalizeRequest(req)
	if err != nil {
		return Snapshot{}, false, err
	}
	if run == nil {
		return Snapshot{}, false, fmt.Errorf("%w: 执行体不能为空", ErrInvalid)
	}
	if m.runner == nil {
		return Snapshot{}, false, ErrStopped
	}
	if ctx == nil {
		ctx = context.Background()
	}
	snap, created, err := m.store.create(ctx, req, m.opts.MaxRunning, m.now())
	if err != nil || !created {
		return snap, created, err
	}
	id := snap.ID
	accepted := m.runner.Go(func(parent context.Context) {
		m.execute(parent, id, run)
	})
	if !accepted {
		final, ferr := m.store.finalize(context.Background(), id, StatusInterrupted,
			"服务正在停止，无法启动任务", m.now())
		if ferr != nil {
			return snap, created, ErrStopped
		}
		return final, created, ErrStopped
	}
	// 同步把 queued 推进到 running：HTTP 重定向后页面立刻看到"进行中"，而不是
	// 一闪而过的 queued。worker 内部也会幂等调用 markRunning。
	_, _ = m.store.markRunning(context.Background(), id, m.now())
	latest, err := m.store.get(context.Background(), id, req.OwnerID, req.Module)
	if err != nil {
		return snap, created, nil
	}
	return latest, created, nil
}

func (m *Manager) execute(parent context.Context, id string, run RunFunc) {
	taskCtx, cancel := context.WithCancelCause(parent)
	m.mu.Lock()
	m.cancels[id] = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
		cancel(nil)
	}()

	cur, err := m.store.getByID(context.Background(), id)
	if err != nil {
		return
	}
	if cur.Status == StatusCancelRequested {
		_, _ = m.store.finalize(context.Background(), id, StatusCancelled,
			firstNonEmpty(cur.CancelReason, "用户取消任务"), m.now())
		return
	}
	if cur.Status.Terminal() {
		return
	}
	st, err := m.store.markRunning(context.Background(), id, m.now())
	if err != nil {
		return
	}
	switch {
	case st == StatusCancelRequested:
		_, _ = m.store.finalize(context.Background(), id, StatusCancelled,
			firstNonEmpty(cur.CancelReason, "用户取消任务"), m.now())
		return
	case st.Terminal():
		return
	}
	if taskCtx.Err() != nil {
		if errors.Is(context.Cause(taskCtx), ErrCancelledByUser) {
			_, _ = m.store.finalize(context.Background(), id, StatusCancelled,
				firstNonEmpty(cur.CancelReason, "用户取消任务"), m.now())
		} else {
			_, _ = m.store.finalize(context.Background(), id, StatusInterrupted, "服务停止，任务未完成", m.now())
		}
		return
	}

	h := &Handle{m: m, id: id}
	var runErr error
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				runErr = fmt.Errorf("任务异常终止：%v", rec)
			}
		}()
		runErr = run(taskCtx, h)
	}()

	cur, err = m.store.getByID(context.Background(), id)
	if err != nil || cur.Status.Terminal() {
		return
	}
	if runErr == nil {
		// 任务体正常返回，说明实际操作已经完成；即使取消或关机恰好同时发生，
		// 也按成功落盘，避免已完成的结果被误报为未完成。
		_, _ = m.store.finalize(context.Background(), id, StatusSucceeded, "", m.now())
		return
	}
	cause := context.Cause(taskCtx)
	switch {
	case cur.Status == StatusCancelRequested || errors.Is(cause, ErrCancelledByUser):
		_, _ = m.store.finalize(context.Background(), id, StatusCancelled,
			firstNonEmpty(cur.CancelReason, "用户取消任务"), m.now())
	case parent.Err() != nil || taskCtx.Err() != nil:
		_, _ = m.store.finalize(context.Background(), id, StatusInterrupted, "服务停止，任务未完成", m.now())
	default:
		_, _ = m.store.finalize(context.Background(), id, StatusFailed, runErr.Error(), m.now())
	}
}

// RequestCancel 请求取消任务。只会把 queued/running 推进到 cancel_requested，
// 并把取消原因 ErrCancelledByUser 传给真实 worker Context；任务最终是否进入
// cancelled 由 worker 退出后落盘（终态不会被覆盖）。重复取消是幂等的。
func (m *Manager) RequestCancel(ctx context.Context, id string, ownerID int64, reason string) (Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	snap, err := m.store.requestCancel(ctx, id, ownerID, reason, m.now())
	if err != nil {
		return Snapshot{}, err
	}
	if snap.Status == StatusCancelRequested {
		m.mu.Lock()
		cancel := m.cancels[id]
		m.mu.Unlock()
		if cancel != nil {
			cancel(ErrCancelledByUser)
		}
	}
	return snap, nil
}

// Get 按 ID + 发起人查询任务快照。不存在或不属于该用户时统一返回 ErrNotFound。
func (m *Manager) Get(ctx context.Context, id string, ownerID int64) (Snapshot, error) {
	return m.store.get(ctx, id, ownerID, "")
}

// GetAny 按 ID 查询任意用户的任务快照，仅供超级管理员全局只读视图使用。
// 只读方法，不参与取消、删除等写操作的归属校验。
func (m *Manager) GetAny(ctx context.Context, id string) (Snapshot, error) {
	return m.store.getByID(ctx, id)
}

// List 返回任务历史与总数。调用方必须自行决定 OwnerID 过滤范围：普通页面
// 总是传入当前登录用户 ID，避免看到别人的任务；超级管理员全局视图可留空。
func (m *Manager) List(ctx context.Context, filter ListFilter) ([]Snapshot, int, error) {
	return m.store.list(ctx, filter, m.now())
}

// Events 返回任务的全部阶段事件（按时间顺序）。所有权校验与 Get 一致。
func (m *Manager) Events(ctx context.Context, id string, ownerID int64) ([]Event, error) {
	return m.store.events(ctx, id, ownerID)
}

// EventsAny 返回任意用户任务的全部阶段事件，仅供超级管理员全局只读视图使用。
func (m *Manager) EventsAny(ctx context.Context, id string) ([]Event, error) {
	return m.store.eventsAny(ctx, id)
}

// Delete 删除一个已进入终态的任务，并级联清理它的事件；非终态返回 ErrActive。
func (m *Manager) Delete(ctx context.Context, id string, ownerID int64) error {
	return m.store.delete(ctx, id, ownerID)
}

// RecoverInterrupted 在进程启动时调用：把上次进程遗留的 queued/running/
// cancel_requested 任务标记为 interrupted，不自动执行任何任务。
func (m *Manager) RecoverInterrupted(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return m.store.recoverInterrupted(ctx, m.now())
}

// PurgeExpired 删除超过构造时 Retention 保留期的终态任务与事件，返回删除的任务数。
func (m *Manager) PurgeExpired(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return m.PurgeBefore(ctx, m.now().Add(-m.opts.Retention))
}

// PurgeBefore 删除在 cutoff 之前进入终态的任务与事件，返回删除的任务数。
// 供应用按系统设置中的保留天数动态清理；不影响运行中的任务。
func (m *Manager) PurgeBefore(ctx context.Context, cutoff time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if cutoff.IsZero() {
		return 0, fmt.Errorf("%w: 清理截止时间不能为空", ErrInvalid)
	}
	return m.store.purgeExpired(ctx, cutoff)
}

func normalizeRequest(req StartRequest) (StartRequest, error) {
	req.Module = strings.TrimSpace(req.Module)
	req.Type = strings.TrimSpace(req.Type)
	req.Title = strings.TrimSpace(req.Title)
	req.OwnerName = strings.TrimSpace(req.OwnerName)
	req.ClientIP = strings.TrimSpace(req.ClientIP)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if req.Module == "" {
		return StartRequest{}, fmt.Errorf("%w: 模块名不能为空", ErrInvalid)
	}
	if req.OwnerID <= 0 {
		return StartRequest{}, fmt.Errorf("%w: 发起人不能为空", ErrInvalid)
	}
	if utf8.RuneCountInString(req.Module) > 64 {
		return StartRequest{}, fmt.Errorf("%w: 模块名过长", ErrInvalid)
	}
	if req.Type == "" {
		req.Type = req.Module
	}
	if req.Title == "" {
		req.Title = req.Type
	}
	if utf8.RuneCountInString(req.Type) > 128 || utf8.RuneCountInString(req.Title) > 200 {
		return StartRequest{}, fmt.Errorf("%w: 任务类型或标题过长", ErrInvalid)
	}
	if utf8.RuneCountInString(req.OwnerName) > 128 {
		req.OwnerName = clipRunes(req.OwnerName, 128)
	}
	if utf8.RuneCountInString(req.ClientIP) > 64 {
		req.ClientIP = clipRunes(req.ClientIP, 64)
	}
	if len(req.IdempotencyKey) > 256 || strings.ContainsRune(req.IdempotencyKey, '\x00') {
		return StartRequest{}, fmt.Errorf("%w: 幂等键不合法", ErrInvalid)
	}
	if req.Total < 0 {
		req.Total = 0
	}
	return req, nil
}

func newID() (string, error) {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}
