package taskcenter

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	raw, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", "00007_task_center.sql"))
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	up := strings.Split(string(raw), "-- +goose Down")[0]
	up = strings.ReplaceAll(up, "-- +goose Up", "")
	if _, err := db.Exec(up); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	rawIP, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", "00008_task_center_client_ip.sql"))
	if err != nil {
		t.Fatalf("read client_ip migration: %v", err)
	}
	upIP := strings.Split(string(rawIP), "-- +goose Down")[0]
	upIP = strings.ReplaceAll(upIP, "-- +goose Up", "")
	if _, err := db.Exec(upIP); err != nil {
		t.Fatalf("apply client_ip migration: %v", err)
	}
	return db
}

func newTestManager(t *testing.T, db *sql.DB, runner Runner, opts Options) *Manager {
	t.Helper()
	m, err := New(db, runner, opts)
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	return m
}

// testRunner 模拟应用 worker.Group 的生命周期：共享 ctx、停止后拒绝新任务、
// Wait 等待所有已接收的任务退出。
type testRunner struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	wg      sync.WaitGroup
}

func newTestRunner() *testRunner {
	ctx, cancel := context.WithCancel(context.Background())
	return &testRunner{ctx: ctx, cancel: cancel}
}

func (r *testRunner) Go(fn func(context.Context)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return false
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		fn(r.ctx)
	}()
	return true
}

func (r *testRunner) Stop() {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		r.cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func waitStatus(t *testing.T, m *Manager, id string, owner int64, want ...Status) Snapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap, err := m.Get(context.Background(), id, owner)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		for _, w := range want {
			if snap.Status == w {
				return snap
			}
		}
		if snap.Status.Terminal() {
			t.Fatalf("task %s reached unexpected terminal %s (%s)", id, snap.Status, snap.Message)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting task %s, last status %s", id, snap.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func submit(t *testing.T, m *Manager, req StartRequest, run RunFunc) Snapshot {
	t.Helper()
	snap, created, err := m.Submit(context.Background(), req, run)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if !created {
		t.Fatalf("expected created task, got existing %s", snap.ID)
	}
	return snap
}

func baseReq(owner int64, key string) StartRequest {
	return StartRequest{Module: "demo", Type: "demo-task", Title: "演示任务", OwnerID: owner, OwnerName: "tester", Total: 10, IdempotencyKey: key}
}

func TestStartRequestPersistsClientIP(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{})
	req := baseReq(1, "client-ip")
	req.ClientIP = "  10.0.0.8  "
	snap := submit(t, m, req, func(ctx context.Context, h *Handle) error { return nil })
	if snap.ClientIP != "10.0.0.8" {
		t.Fatalf("submitted client ip = %q, want 10.0.0.8", snap.ClientIP)
	}
	snap = waitStatus(t, m, snap.ID, 1, StatusSucceeded)
	if snap.ClientIP != "10.0.0.8" {
		t.Fatalf("persisted client ip = %q, want 10.0.0.8", snap.ClientIP)
	}
}

func TestStatusTransitionsTerminalProtectionAndEvents(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{})

	started := make(chan struct{})
	release := make(chan struct{})
	var handle *Handle
	snap := submit(t, m, baseReq(1, "k1"), func(ctx context.Context, h *Handle) error {
		handle = h
		close(started)
		<-release
		if err := h.Progress(4); err != nil {
			return err
		}
		if err := h.Stage("import", "已处理 4 行"); err != nil {
			return err
		}
		if err := h.SetStats([]Stat{{Key: "created", Label: "已创建", Value: 3}, {Key: "failed", Label: "失败", Value: 1}}); err != nil {
			return err
		}
		if err := h.AddError(2, "第 2 行邮箱重复"); err != nil {
			return err
		}
		return nil
	})
	if snap.Status != StatusRunning {
		t.Fatalf("Submit should synchronously expose running, got %s", snap.Status)
	}
	<-started
	close(release)
	final := waitStatus(t, m, snap.ID, 1, StatusSucceeded)
	if final.Done != 4 || len(final.Stats) != 2 || final.ErrorTotal != 1 || len(final.Errors) != 1 {
		t.Fatalf("unexpected final snapshot: %+v", final)
	}
	if final.FinishedAt == nil || final.StartedAt == nil {
		t.Fatalf("timestamps missing: %+v", final)
	}
	// 终态后不允许再被进度/统计/错误/阶段事件覆盖。
	if err := handle.Progress(99); !errors.Is(err, ErrFinished) {
		t.Fatalf("progress after terminal = %v, want ErrFinished", err)
	}
	if err := handle.SetStats([]Stat{{Key: "x", Value: 1}}); !errors.Is(err, ErrFinished) {
		t.Fatalf("stats after terminal = %v, want ErrFinished", err)
	}
	if err := handle.AddError(1, "late"); !errors.Is(err, ErrFinished) {
		t.Fatalf("error after terminal = %v, want ErrFinished", err)
	}
	if err := handle.Stage("late", "late"); !errors.Is(err, ErrFinished) {
		t.Fatalf("stage after terminal = %v, want ErrFinished", err)
	}
	if _, err := m.RequestCancel(context.Background(), snap.ID, 1, "late"); !errors.Is(err, ErrFinished) {
		t.Fatalf("cancel after terminal = %v, want ErrFinished", err)
	}
	events, err := m.Events(context.Background(), snap.ID, 1)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	var types []string
	for _, ev := range events {
		types = append(types, ev.Type)
	}
	want := []string{EventCreated, EventStarted, EventStage, EventSucceeded}
	if strings.Join(types, ",") != strings.Join(want, ",") {
		t.Fatalf("event types = %v, want %v", types, want)
	}
	if events[2].Stage != "import" || events[2].Message != "已处理 4 行" {
		t.Fatalf("stage event mismatch: %+v", events[2])
	}
}

func TestFailureAndPanicAndMessageClipping(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{})

	failed := submit(t, m, baseReq(1, "fail"), func(ctx context.Context, h *Handle) error {
		return errors.New("boom")
	})
	final := waitStatus(t, m, failed.ID, 1, StatusFailed)
	if final.Message != "boom" || final.ErrorTotal != 1 || len(final.Errors) != 1 || final.Errors[0].Message != "boom" {
		t.Fatalf("failed snapshot mismatch: %+v", final)
	}

	panicked := submit(t, m, baseReq(1, "panic"), func(ctx context.Context, h *Handle) error {
		panic("炸了")
	})
	final = waitStatus(t, m, panicked.ID, 1, StatusFailed)
	if !strings.Contains(final.Message, "任务异常终止") || !strings.Contains(final.Message, "炸了") {
		t.Fatalf("panic message not recorded: %+v", final)
	}

	long := strings.Repeat("错", MaxErrorMessageRunes+50)
	clipped := submit(t, m, baseReq(1, "long"), func(ctx context.Context, h *Handle) error {
		return errors.New(long)
	})
	final = waitStatus(t, m, clipped.ID, 1, StatusFailed)
	if utf8.RuneCountInString(final.Message) != MaxErrorMessageRunes || !strings.HasSuffix(final.Message, "…") {
		t.Fatalf("long message not clipped to %d runes: %d", MaxErrorMessageRunes, utf8.RuneCountInString(final.Message))
	}
}

func TestUserCancelPropagatesToWorkerContext(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{})

	causeCh := make(chan error, 1)
	started := make(chan struct{})
	snap := submit(t, m, baseReq(1, "cancel"), func(ctx context.Context, h *Handle) error {
		close(started)
		<-ctx.Done()
		causeCh <- context.Cause(ctx)
		return ctx.Err()
	})
	<-started
	if _, err := m.RequestCancel(context.Background(), snap.ID, 999, "越权"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner cancel = %v, want ErrNotFound", err)
	}
	got, err := m.RequestCancel(context.Background(), snap.ID, 1, "管理员要求取消")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if got.Status != StatusCancelRequested || got.CancelRequestedAt == nil {
		t.Fatalf("after cancel request: %+v", got)
	}
	// 重复取消是幂等的。
	again, err := m.RequestCancel(context.Background(), snap.ID, 1, "重复点击")
	if err != nil || again.Status != StatusCancelRequested {
		t.Fatalf("second cancel = %+v, %v", again, err)
	}
	if cause := <-causeCh; !errors.Is(cause, ErrCancelledByUser) {
		t.Fatalf("worker ctx cause = %v, want ErrCancelledByUser", cause)
	}
	final := waitStatus(t, m, snap.ID, 1, StatusCancelled)
	if final.Message != "管理员要求取消" || final.CancelReason != "管理员要求取消" {
		t.Fatalf("cancel message mismatch: %+v", final)
	}
	if len(final.Errors) != 0 {
		t.Fatalf("user cancel should not count as error: %+v", final.Errors)
	}
	events, _ := m.Events(context.Background(), snap.ID, 1)
	last := events[len(events)-1]
	if last.Type != EventCancelled {
		t.Fatalf("last event = %+v, want cancelled", last)
	}
}

func TestCancelBeforeWorkerStartsDoesNotRunTask(t *testing.T) {
	db := newTestDB(t)
	dr := &deferredRunner{}
	m := newTestManager(t, db, dr, Options{})
	var ran atomic.Bool
	snap := submit(t, m, baseReq(1, "early-cancel"), func(ctx context.Context, h *Handle) error {
		ran.Store(true)
		return nil
	})
	got, err := m.RequestCancel(context.Background(), snap.ID, 1, "提前取消")
	if err != nil || got.Status != StatusCancelRequested {
		t.Fatalf("early cancel = %+v, %v", got, err)
	}
	if dr.fn == nil {
		t.Fatal("runner did not capture task function")
	}
	dr.fn(dr.ctx)
	final := waitStatus(t, m, snap.ID, 1, StatusCancelled)
	if ran.Load() {
		t.Fatal("cancelled-before-start task must not execute")
	}
	if final.Message != "提前取消" {
		t.Fatalf("message = %q", final.Message)
	}
}

type deferredRunner struct {
	ctx context.Context
	fn  func(context.Context)
}

func (d *deferredRunner) Go(fn func(context.Context)) bool {
	d.ctx = context.Background()
	d.fn = fn
	return true
}

func TestShutdownMarksInterruptedDistinctFromUserCancel(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	m := newTestManager(t, db, runner, Options{})
	started := make(chan struct{})
	snap := submit(t, m, baseReq(1, "shutdown"), func(ctx context.Context, h *Handle) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	<-started
	runner.Stop()
	final, err := m.Get(context.Background(), snap.ID, 1)
	if err != nil {
		t.Fatalf("get after stop: %v", err)
	}
	if final.Status != StatusInterrupted || final.Message != "服务停止，任务未完成" {
		t.Fatalf("shutdown status = %+v, want interrupted", final)
	}
	// worker 已停止后再提交任务：不能启动，落盘 interrupted 并返回 ErrStopped。
	late, created, err := m.Submit(context.Background(), baseReq(1, "late"), func(ctx context.Context, h *Handle) error { return nil })
	if !errors.Is(err, ErrStopped) || !created || late.Status != StatusInterrupted {
		t.Fatalf("submit after stop = %+v created=%v err=%v", late, created, err)
	}
}

func TestRecoverInterruptedOnRestartMarksLeftoversWithoutExecuting(t *testing.T) {
	db := newTestDB(t)
	now := time.Unix(1700000000, 0)
	seed := newTestManager(t, db, nil, Options{Now: func() time.Time { return now }})
	for i, st := range []Status{StatusQueued, StatusRunning, StatusCancelRequested, StatusSucceeded} {
		id := "task-" + string(rune('a'+i))
		if _, err := db.Exec(`INSERT INTO task_center_tasks
			(id, module, task_type, title, owner_id, owner_name, status, total, done, stats, errors, error_total, created_at, updated_at)
			VALUES (?, 'demo', 'demo-task', '遗留任务', 1, 'u', ?, 1, 0, '[]', '[]', 0, ?, ?)`,
			id, string(st), now.Unix(), now.Unix()); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
		if _, err := db.Exec(`INSERT INTO task_center_events (task_id, event_type, stage, message, created_at) VALUES (?, 'created', '', '任务已创建', ?)`, id, now.Unix()); err != nil {
			t.Fatalf("seed event: %v", err)
		}
	}
	_ = seed
	var executed atomic.Int32
	m := newTestManager(t, db, &countingRunner{n: &executed}, Options{Now: func() time.Time { return now.Add(time.Hour) }})
	n, err := m.RecoverInterrupted(context.Background())
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if n != 3 {
		t.Fatalf("recovered = %d, want 3", n)
	}
	if executed.Load() != 0 {
		t.Fatalf("recover must not execute tasks, executed=%d", executed.Load())
	}
	for i, want := range []Status{StatusInterrupted, StatusInterrupted, StatusInterrupted, StatusSucceeded} {
		id := "task-" + string(rune('a'+i))
		snap, err := m.Get(context.Background(), id, 1)
		if err != nil {
			t.Fatalf("get %s: %v", id, err)
		}
		if snap.Status != want {
			t.Fatalf("%s status = %s, want %s", id, snap.Status, want)
		}
		if want == StatusInterrupted && snap.Message != "服务重启，任务已中断" {
			t.Fatalf("%s message = %q", id, snap.Message)
		}
	}
	// 再次启动不应重复产生事件。
	again, err := m.RecoverInterrupted(context.Background())
	if err != nil || again != 0 {
		t.Fatalf("second recover = %d, %v", again, err)
	}
}

type countingRunner struct{ n *atomic.Int32 }

func (c *countingRunner) Go(fn func(context.Context)) bool {
	c.n.Add(1)
	go fn(context.Background())
	return true
}

func TestIdempotencyAndMaxRunning(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{MaxRunning: 1})
	release := make(chan struct{})
	started := make(chan struct{})
	var runs atomic.Int32
	run := func(ctx context.Context, h *Handle) error {
		runs.Add(1)
		close(started)
		<-release
		return nil
	}
	first := submit(t, m, baseReq(1, "same-key"), run)
	<-started
	second, created, err := m.Submit(context.Background(), baseReq(1, "same-key"), run)
	if err != nil || created || second.ID != first.ID {
		t.Fatalf("idempotent submit = %+v created=%v err=%v", second, created, err)
	}
	if runs.Load() != 1 {
		t.Fatalf("idempotent task executed %d times", runs.Load())
	}
	if _, created, err := m.Submit(context.Background(), baseReq(1, "other-key"), run); !errors.Is(err, ErrTooManyRunning) || created {
		t.Fatalf("max running submit = created=%v err=%v, want ErrTooManyRunning", created, err)
	}
	// 不同用户使用相同幂等键互不影响，但当前并发已满。
	if _, _, err := m.Submit(context.Background(), baseReq(2, "same-key"), run); !errors.Is(err, ErrTooManyRunning) {
		t.Fatalf("other owner same key err = %v", err)
	}
	close(release)
	waitStatus(t, m, first.ID, 1, StatusSucceeded)
	// 终态任务保留期内相同幂等键仍返回旧任务，不重新执行。
	third, created, err := m.Submit(context.Background(), baseReq(1, "same-key"), run)
	if err != nil || created || third.ID != first.ID {
		t.Fatalf("terminal idempotent submit = %+v created=%v err=%v", third, created, err)
	}
	if runs.Load() != 1 {
		t.Fatalf("runs = %d, want 1", runs.Load())
	}
	// 原任务结束后名额释放。
	other := submit(t, m, baseReq(1, "new-key"), func(ctx context.Context, h *Handle) error { return nil })
	waitStatus(t, m, other.ID, 1, StatusSucceeded)
}

func TestEventErrorLimitsAndCascadeDelete(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{MaxErrors: 2, MaxEvents: 3})
	longMsg := strings.Repeat("a", MaxEventMessageRunes+20)
	snap := submit(t, m, baseReq(1, "limits"), func(ctx context.Context, h *Handle) error {
		for i := 1; i <= 3; i++ {
			_ = h.AddError(i, strings.Repeat("错", MaxErrorMessageRunes+5))
		}
		for i := 0; i < 5; i++ {
			_ = h.Stage(strings.Repeat("s", MaxEventStageRunes+5), longMsg)
		}
		return nil
	})
	final := waitStatus(t, m, snap.ID, 1, StatusSucceeded)
	if final.ErrorTotal != 3 || len(final.Errors) != 2 {
		t.Fatalf("error cap mismatch total=%d len=%d", final.ErrorTotal, len(final.Errors))
	}
	if utf8.RuneCountInString(final.Errors[0].Message) != MaxErrorMessageRunes {
		t.Fatalf("stored error message not clipped")
	}
	events, err := m.Events(context.Background(), snap.ID, 1)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("events len=%d, want 3", len(events))
	}
	if utf8.RuneCountInString(events[0].Message) != MaxEventMessageRunes || utf8.RuneCountInString(events[0].Stage) != MaxEventStageRunes {
		t.Fatalf("event message/stage not clipped: %d/%d", utf8.RuneCountInString(events[0].Message), utf8.RuneCountInString(events[0].Stage))
	}
	if _, err := m.Events(context.Background(), snap.ID, 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner events = %v, want ErrNotFound", err)
	}
	if err := m.Delete(context.Background(), snap.ID, 2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other owner delete = %v", err)
	}
	if err := m.Delete(context.Background(), snap.ID, 1); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := m.Get(context.Background(), snap.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete = %v", err)
	}
	var eventsLeft, tasksLeft int
	_ = db.QueryRow(`SELECT COUNT(*) FROM task_center_events WHERE task_id = ?`, snap.ID).Scan(&eventsLeft)
	_ = db.QueryRow(`SELECT COUNT(*) FROM task_center_tasks WHERE id = ?`, snap.ID).Scan(&tasksLeft)
	if eventsLeft != 0 || tasksLeft != 0 {
		t.Fatalf("cascade delete left tasks=%d events=%d", tasksLeft, eventsLeft)
	}
}

func TestDeleteRejectsActiveTask(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{})
	started := make(chan struct{})
	release := make(chan struct{})
	snap := submit(t, m, baseReq(1, "active-delete"), func(ctx context.Context, h *Handle) error {
		close(started)
		<-release
		return nil
	})
	<-started
	if err := m.Delete(context.Background(), snap.ID, 1); !errors.Is(err, ErrActive) {
		t.Fatalf("delete active = %v, want ErrActive", err)
	}
	close(release)
	waitStatus(t, m, snap.ID, 1, StatusSucceeded)
}

func TestListFilterOwnershipSearchPagination(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	now := time.Unix(1700000000, 0)
	var mu sync.Mutex
	m := newTestManager(t, db, runner, Options{Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}})
	makeTask := func(owner int64, module, title string) Snapshot {
		mu.Lock()
		now = now.Add(time.Second)
		mu.Unlock()
		return submit(t, m, StartRequest{Module: module, Type: "t", Title: title, OwnerID: owner, OwnerName: "u", IdempotencyKey: title + module}, func(ctx context.Context, h *Handle) error { return nil })
	}
	a := makeTask(1, "users-import", "导入 A")
	b := makeTask(1, "backup", "备份 100% 完成")
	c := makeTask(2, "backup", "别人的备份")
	for _, s := range []Snapshot{a, b, c} {
		waitStatus(t, m, s.ID, s.OwnerID, StatusSucceeded)
	}
	items, total, err := m.List(context.Background(), ListFilter{OwnerID: 1})
	if err != nil || total != 2 || len(items) != 2 {
		t.Fatalf("list owner1 = len %d total %d err %v", len(items), total, err)
	}
	if items[0].ID != b.ID || items[1].ID != a.ID {
		t.Fatalf("list order = %s,%s want newest first", items[0].ID, items[1].ID)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerID: 1, Module: "backup"})
	if total != 1 || len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("module filter = %+v total=%d", items, total)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerID: 1, Query: "100%"})
	if total != 1 || len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("literal %% search = %+v total=%d", items, total)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerID: 1, Query: "%"})
	if total != 1 || len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("percent search should not match all: %+v total=%d", items, total)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerID: 1, Query: "导入"})
	if total != 1 || items[0].ID != a.ID {
		t.Fatalf("title search = %+v total=%d", items, total)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerID: 1, Status: StatusFailed})
	if total != 0 || len(items) != 0 {
		t.Fatalf("status filter = %+v total=%d", items, total)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerID: 1, Limit: 1, Offset: 1})
	if total != 2 || len(items) != 1 || items[0].ID != a.ID {
		t.Fatalf("pagination = %+v total=%d", items, total)
	}
	if _, err := db.Exec(`UPDATE task_center_tasks SET owner_name = 'alice' WHERE id = ?`, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE task_center_tasks SET owner_name = 'bob' WHERE id = ?`, c.ID); err != nil {
		t.Fatal(err)
	}
	items, total, _ = m.List(context.Background(), ListFilter{OwnerName: "ali"})
	if total != 1 || len(items) != 1 || items[0].ID != b.ID {
		t.Fatalf("owner name filter = %+v total=%d", items, total)
	}
	// 管理员只读接口可以跨用户查看，但不放宽取消/删除的所有权校验。
	if _, err := m.Get(context.Background(), c.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner Get = %v, want ErrNotFound", err)
	}
	snapAny, err := m.GetAny(context.Background(), c.ID)
	if err != nil || snapAny.OwnerID != 2 {
		t.Fatalf("GetAny = %+v, %v", snapAny, err)
	}
	if events, err := m.EventsAny(context.Background(), c.ID); err != nil || len(events) == 0 {
		t.Fatalf("EventsAny = %v, %v", events, err)
	}
	if _, err := m.RequestCancel(context.Background(), c.ID, 1, "越权取消"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner RequestCancel = %v, want ErrNotFound", err)
	}
	if err := m.Delete(context.Background(), c.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-owner Delete = %v, want ErrNotFound", err)
	}
	if _, _, err := m.List(context.Background(), ListFilter{Status: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid status filter = %v, want ErrInvalid", err)
	}
}

func TestPurgeExpiredReleasesIdempotencyKey(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	var mu sync.Mutex
	now := time.Unix(1700000000, 0)
	m := newTestManager(t, db, runner, Options{Retention: time.Hour, Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}})
	first := submit(t, m, baseReq(1, "reuse"), func(ctx context.Context, h *Handle) error { return nil })
	waitStatus(t, m, first.ID, 1, StatusSucceeded)
	mu.Lock()
	now = now.Add(2 * time.Hour)
	mu.Unlock()
	n, err := m.PurgeExpired(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	if _, err := m.Get(context.Background(), first.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("purged task still exists: %v", err)
	}
	second, created, err := m.Submit(context.Background(), baseReq(1, "reuse"), func(ctx context.Context, h *Handle) error { return nil })
	if err != nil || !created || second.ID == first.ID {
		t.Fatalf("reuse after purge = %+v created=%v err=%v", second, created, err)
	}
	waitStatus(t, m, second.ID, 1, StatusSucceeded)
}

func TestPurgeBeforeUsesCutoff(t *testing.T) {
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	var mu sync.Mutex
	now := time.Unix(1700000000, 0)
	m := newTestManager(t, db, runner, Options{Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}})
	first := submit(t, m, baseReq(1, "first"), func(ctx context.Context, h *Handle) error { return nil })
	waitStatus(t, m, first.ID, 1, StatusSucceeded)
	mu.Lock()
	now = now.Add(2 * time.Hour)
	mu.Unlock()
	second := submit(t, m, baseReq(1, "second"), func(ctx context.Context, h *Handle) error { return nil })
	waitStatus(t, m, second.ID, 1, StatusSucceeded)

	// 截止时间落在 first 与 second 之间：只清理更早的 first。
	cutoff := time.Unix(1700003600, 0)
	n, err := m.PurgeBefore(context.Background(), cutoff)
	if err != nil || n != 1 {
		t.Fatalf("purge before = %d, %v", n, err)
	}
	if _, err := m.Get(context.Background(), first.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("first task still exists: %v", err)
	}
	if _, err := m.Get(context.Background(), second.ID, 1); err != nil {
		t.Fatalf("second task should survive: %v", err)
	}
	if _, err := m.PurgeBefore(context.Background(), time.Time{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero cutoff = %v, want ErrInvalid", err)
	}
}

func TestSubmitValidationAndNilRunner(t *testing.T) {
	db := newTestDB(t)
	m := newTestManager(t, db, nil, Options{})
	if _, _, err := m.Submit(context.Background(), baseReq(1, "k"), func(ctx context.Context, h *Handle) error { return nil }); !errors.Is(err, ErrStopped) {
		t.Fatalf("nil runner submit = %v, want ErrStopped", err)
	}
	if _, _, err := m.Submit(context.Background(), StartRequest{Module: "demo"}, func(ctx context.Context, h *Handle) error { return nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing owner submit = %v, want ErrInvalid", err)
	}
	if _, _, err := m.Submit(context.Background(), baseReq(1, "k"), nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("nil run submit = %v, want ErrInvalid", err)
	}
}

func TestSnapshotJSONKeepsLegacySixFields(t *testing.T) {
	snap := Snapshot{
		ID: "id1", Module: "users-import", Type: "users-import", Title: "导入用户",
		OwnerID: 7, Status: StatusSucceeded, Total: 5, Done: 5, ErrorTotal: 1,
		Stats:     []Stat{{Key: "created", Label: "已创建", Value: 4}},
		Errors:    []Entry{{Line: 2, Message: "bad"}},
		CreatedAt: time.Unix(1700000000, 0), UpdatedAt: time.Unix(1700000001, 0),
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		Status     Status  `json:"status"`
		Total      int     `json:"total"`
		Done       int     `json:"done"`
		Stats      []Stat  `json:"stats"`
		Errors     []Entry `json:"errors"`
		ErrorTotal int     `json:"error_total"`
	}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		t.Fatalf("legacy decode: %v", err)
	}
	if legacy.Status != StatusSucceeded || legacy.Total != 5 || legacy.Done != 5 || legacy.ErrorTotal != 1 || len(legacy.Stats) != 1 || len(legacy.Errors) != 1 {
		t.Fatalf("legacy fields mismatch: %+v", legacy)
	}
	if strings.Contains(string(raw), `"stats":null`) || strings.Contains(string(raw), `"errors":null`) {
		t.Fatalf("nil slices must serialize as arrays: %s", raw)
	}
}

func TestTimeoutAndConcurrencyCancelNoOverwriteTerminal(t *testing.T) {
	// 已验证用户取消与服务停止的区分；这里覆盖终态不会被迟到的取消覆盖。
	db := newTestDB(t)
	runner := newTestRunner()
	defer runner.Stop()
	m := newTestManager(t, db, runner, Options{})
	snap := submit(t, m, baseReq(1, "late-cancel"), func(ctx context.Context, h *Handle) error { return nil })
	waitStatus(t, m, snap.ID, 1, StatusSucceeded)
	if _, err := m.RequestCancel(context.Background(), snap.ID, 1, "late"); !errors.Is(err, ErrFinished) {
		t.Fatalf("late cancel = %v", err)
	}
	final, _ := m.Get(context.Background(), snap.ID, 1)
	if final.Status != StatusSucceeded {
		t.Fatalf("terminal overwritten: %+v", final)
	}
}
