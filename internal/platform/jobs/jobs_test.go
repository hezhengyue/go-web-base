package jobs

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func newTestManager(opt Options) (*Manager, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	opt.Now = clock.Now
	return New(opt), clock
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestTaskLifecycle(t *testing.T) {
	m, clock := newTestManager(Options{})
	id, err := m.Start("persons", 7, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Progress(id, 40); err != nil {
		t.Fatal(err)
	}
	if err := m.SetStats(id, []Stat{{Key: "created", Label: "新增", Value: 30}, {Key: "updated", Label: "更新", Value: 10}}); err != nil {
		t.Fatal(err)
	}
	if err := m.AddError(id, 12, "手机号格式不正确"); err != nil {
		t.Fatal(err)
	}
	clock.Advance(time.Minute)

	snap, ok := m.Lookup(id, 7)
	if !ok {
		t.Fatal("lookup own task failed")
	}
	if snap.Status != StatusRunning || snap.Done != 40 || snap.Total != 100 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Percent() != 40 {
		t.Fatalf("percent = %d, want 40", snap.Percent())
	}
	if len(snap.Stats) != 2 || snap.Stats[0].Label != "新增" {
		t.Fatalf("stats = %+v", snap.Stats)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Line != 12 || snap.ErrorTotal != 1 {
		t.Fatalf("errors = %+v total=%d", snap.Errors, snap.ErrorTotal)
	}

	if err := m.Finish(id); err != nil {
		t.Fatal(err)
	}
	snap, _ = m.Lookup(id, 7)
	if snap.Status != StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", snap.Status)
	}
	if err := m.Progress(id, 50); !errors.Is(err, ErrFinished) {
		t.Fatalf("progress after finish = %v, want ErrFinished", err)
	}
}

func TestLookupRejectsOtherOwners(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, err := m.Start("persons", 7, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Lookup(id, 8); ok {
		t.Fatal("another user can read the task")
	}
	if _, ok := m.Lookup("missing", 7); ok {
		t.Fatal("unknown task id returned a snapshot")
	}
}

func TestRunningLimit(t *testing.T) {
	m, _ := newTestManager(Options{MaxRunning: 2})
	if _, err := m.Start("persons", 1, 10); err != nil {
		t.Fatal(err)
	}
	second, err := m.Start("persons", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start("persons", 1, 10); !errors.Is(err, ErrTooManyRunning) {
		t.Fatalf("third task = %v, want ErrTooManyRunning", err)
	}
	// 结束一个之后名额释放。
	if err := m.Finish(second); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start("persons", 1, 10); err != nil {
		t.Fatalf("start after finish = %v", err)
	}
}

func TestExpiredTasksArePurged(t *testing.T) {
	m, clock := newTestManager(Options{TTL: time.Minute})
	id, err := m.Start("persons", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(id); err != nil {
		t.Fatal(err)
	}
	clock.Advance(30 * time.Second)
	if _, ok := m.Lookup(id, 1); !ok {
		t.Fatal("task purged before TTL")
	}
	clock.Advance(31 * time.Second)
	if _, ok := m.Lookup(id, 1); ok {
		t.Fatal("task survived past TTL")
	}
	if n := m.Purge(); n != 0 {
		t.Fatalf("purge removed %d after lookup already cleaned", n)
	}
}

func TestRunningTaskNeverPurged(t *testing.T) {
	m, clock := newTestManager(Options{TTL: time.Minute})
	id, _ := m.Start("persons", 1, 10)
	clock.Advance(time.Hour)
	if removed := m.Purge(); removed != 0 {
		t.Fatalf("purge removed %d running tasks", removed)
	}
	if _, ok := m.Lookup(id, 1); !ok {
		t.Fatal("running task disappeared")
	}
}

func TestStaleRunningTaskIsFailed(t *testing.T) {
	m, clock := newTestManager(Options{MaxRunning: 1, StaleAfter: time.Minute, TTL: time.Hour})
	id, err := m.Start("persons", 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start("persons", 1, 10); !errors.Is(err, ErrTooManyRunning) {
		t.Fatalf("second task = %v, want ErrTooManyRunning", err)
	}
	// 持续更新就不会被误判。
	clock.Advance(59 * time.Second)
	if err := m.Progress(id, 1); err != nil {
		t.Fatal(err)
	}
	clock.Advance(59 * time.Second)
	if _, err := m.Start("persons", 1, 10); !errors.Is(err, ErrTooManyRunning) {
		t.Fatalf("task marked stale too early: %v", err)
	}
	// 再过一个超时周期没有任何更新，自动判失败并释放名额。
	clock.Advance(2 * time.Second)
	snap, ok := m.Lookup(id, 1)
	if !ok {
		t.Fatal("stale task disappeared instead of failing")
	}
	if snap.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", snap.Status)
	}
	if snap.ErrorTotal != 1 || len(snap.Errors) != 1 || snap.Errors[0].Message != StaleMessage {
		t.Fatalf("stale errors = %+v", snap.Errors)
	}
	if _, err := m.Start("persons", 1, 10); err != nil {
		t.Fatalf("slot not released: %v", err)
	}
}

func TestStaleDetectionCanBeDisabled(t *testing.T) {
	m, clock := newTestManager(Options{StaleAfter: -1})
	id, _ := m.Start("persons", 1, 10)
	clock.Advance(24 * time.Hour)
	if snap, ok := m.Lookup(id, 1); !ok || snap.Status != StatusRunning {
		t.Fatalf("disabled stale detection changed task: %+v ok=%v", snap, ok)
	}
}

func TestSnapshotEmptyListsAreArrays(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, err := m.Start("persons", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	snap, ok := m.Lookup(id, 1)
	if !ok {
		t.Fatal("lookup failed")
	}
	if snap.Stats == nil || snap.Errors == nil {
		t.Fatalf("empty lists must not be nil: %+v", snap)
	}
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(`"stats":[]`)) || !bytes.Contains(body, []byte(`"errors":[]`)) {
		t.Fatalf("json = %s, want empty arrays", body)
	}
}

func TestErrorsAreCapped(t *testing.T) {
	m, _ := newTestManager(Options{MaxErrors: 3})
	id, _ := m.Start("persons", 1, 10)
	for i := 0; i < 6; i++ {
		if err := m.AddError(id, i+1, "坏行"); err != nil {
			t.Fatal(err)
		}
	}
	snap, _ := m.Lookup(id, 1)
	if len(snap.Errors) != 3 {
		t.Fatalf("kept %d errors, want 3", len(snap.Errors))
	}
	if snap.ErrorTotal != 6 {
		t.Fatalf("error total = %d, want 6", snap.ErrorTotal)
	}
}

// 单条错误消息必须有长度上限：业务把整行异常 CSV 塞进 message 时，
// 不能靠 MaxErrors 的条数上限兜住内存。行号和错误总数不受影响。
func TestErrorMessageIsClipped(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, _ := m.Start("persons", 1, 10)

	long := strings.Repeat("错", MaxErrorMessageRunes*5)
	if err := m.AddError(id, 7, long); err != nil {
		t.Fatal(err)
	}
	if err := m.AddError(id, 8, "短消息"); err != nil {
		t.Fatal(err)
	}
	snap, _ := m.Lookup(id, 1)
	if len(snap.Errors) != 2 || snap.ErrorTotal != 2 {
		t.Fatalf("errors = %d total = %d, want 2/2", len(snap.Errors), snap.ErrorTotal)
	}
	clipped := snap.Errors[0]
	if got := utf8.RuneCountInString(clipped.Message); got != MaxErrorMessageRunes {
		t.Fatalf("message runes = %d, want %d", got, MaxErrorMessageRunes)
	}
	if !utf8.ValidString(clipped.Message) || !strings.HasSuffix(clipped.Message, "…") {
		t.Fatalf("clipped message is not a valid UTF-8 prefix: %q", clipped.Message[:32])
	}
	if clipped.Line != 7 {
		t.Fatalf("line = %d, want 7", clipped.Line)
	}
	if snap.Errors[1].Message != "短消息" {
		t.Fatalf("short message was modified: %q", snap.Errors[1].Message)
	}

	// Fail 走同一套限制。
	id2, _ := m.Start("persons", 1, 10)
	if err := m.Fail(id2, strings.Repeat("失", MaxErrorMessageRunes*3)); err != nil {
		t.Fatal(err)
	}
	failed, _ := m.Lookup(id2, 1)
	if len(failed.Errors) != 1 || failed.ErrorTotal != 1 {
		t.Fatalf("fail errors = %d total = %d, want 1/1", len(failed.Errors), failed.ErrorTotal)
	}
	if got := utf8.RuneCountInString(failed.Errors[0].Message); got != MaxErrorMessageRunes {
		t.Fatalf("fail message runes = %d, want %d", got, MaxErrorMessageRunes)
	}
}

func TestProgressIsClamped(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, _ := m.Start("persons", 1, 10)
	if err := m.Progress(id, -5); err != nil {
		t.Fatal(err)
	}
	if snap, _ := m.Lookup(id, 1); snap.Done != 0 {
		t.Fatalf("done = %d, want 0", snap.Done)
	}
	if err := m.Progress(id, 999); err != nil {
		t.Fatal(err)
	}
	if snap, _ := m.Lookup(id, 1); snap.Done != 10 || snap.Percent() != 100 {
		t.Fatalf("done = %d percent = %d, want 10/100", snap.Done, snap.Percent())
	}
}

func TestSnapshotIsDetached(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, _ := m.Start("persons", 1, 10)
	stats := []Stat{{Key: "created", Label: "新增", Value: 1}}
	if err := m.SetStats(id, stats); err != nil {
		t.Fatal(err)
	}
	stats[0].Value = 99 // 调用方改自己的切片
	snap, _ := m.Lookup(id, 1)
	if snap.Stats[0].Value != 1 {
		t.Fatalf("internal stats mutated: %+v", snap.Stats)
	}
	snap.Stats[0].Value = 42 // 改快照
	again, _ := m.Lookup(id, 1)
	if again.Stats[0].Value != 1 {
		t.Fatal("snapshot aliases internal state")
	}
}

func TestFailRecordsReason(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, _ := m.Start("persons", 1, 10)
	if err := m.Fail(id, "数据库连接已断开"); err != nil {
		t.Fatal(err)
	}
	snap, _ := m.Lookup(id, 1)
	if snap.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", snap.Status)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Message == "" {
		t.Fatalf("fail reason missing: %+v", snap.Errors)
	}
}

// 并发更新不能 panic、不能丢任务：每个 goroutine 改自己的任务。
func TestConcurrentUpdates(t *testing.T) {
	m, _ := newTestManager(Options{MaxRunning: 32})
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id, err := m.Start("persons", int64(n), 100)
			if err != nil {
				t.Errorf("start: %v", err)
				return
			}
			for step := 1; step <= 20; step++ {
				if err := m.Progress(id, step*5); err != nil {
					t.Errorf("progress: %v", err)
					return
				}
				if err := m.AddError(id, step, "并发写入"); err != nil {
					t.Errorf("add error: %v", err)
					return
				}
			}
			if err := m.Finish(id); err != nil {
				t.Errorf("finish: %v", err)
			}
			snap, ok := m.Lookup(id, int64(n))
			if !ok || snap.Status != StatusSucceeded || snap.ErrorTotal != 20 {
				t.Errorf("snapshot after finish = %+v ok=%v", snap, ok)
			}
		}(i)
	}
	wg.Wait()
}

// total=0 表示总量未知：done 只保证非负，可以一直累加。
func TestProgressWithoutTotalKeepsCounting(t *testing.T) {
	m, _ := newTestManager(Options{})
	id, err := m.Start("persons", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Progress(id, 7); err != nil {
		t.Fatal(err)
	}
	if snap, _ := m.Lookup(id, 1); snap.Done != 7 {
		t.Fatalf("done = %d, want 7", snap.Done)
	}
	if err := m.Progress(id, 120); err != nil {
		t.Fatal(err)
	}
	snap, _ := m.Lookup(id, 1)
	if snap.Done != 120 {
		t.Fatalf("done = %d, want 120", snap.Done)
	}
	if snap.Percent() != 0 {
		t.Fatalf("percent = %d, want 0 when total is unknown", snap.Percent())
	}
	if err := m.Progress(id, -3); err != nil {
		t.Fatal(err)
	}
	if snap, _ := m.Lookup(id, 1); snap.Done != 0 {
		t.Fatalf("done = %d, want 0", snap.Done)
	}
}

func TestStartOnceReturnsExistingTask(t *testing.T) {
	m, _ := newTestManager(Options{})
	id1, created1, err := m.StartOnce("persons", 7, "upload-1", 100)
	if err != nil || !created1 {
		t.Fatalf("first StartOnce = %q created=%v err=%v", id1, created1, err)
	}
	id2, created2, err := m.StartOnce("persons", 7, "upload-1", 100)
	if err != nil || created2 || id2 != id1 {
		t.Fatalf("second StartOnce = %q created=%v err=%v, want %q created=false", id2, created2, err, id1)
	}
	// 不同 owner 不共享幂等键。
	if id, created, err := m.StartOnce("persons", 8, "upload-1", 100); err != nil || !created || id == id1 {
		t.Fatalf("other owner = %q created=%v err=%v", id, created, err)
	}
	// 不同 key 允许并发创建。
	if id, created, err := m.StartOnce("persons", 7, "upload-2", 100); err != nil || !created || id == id1 {
		t.Fatalf("other key = %q created=%v err=%v", id, created, err)
	}
	// 结束后 TTL 内仍然复用，业务不会重复跑同一份文件。
	if err := m.Finish(id1); err != nil {
		t.Fatal(err)
	}
	id3, created3, err := m.StartOnce("persons", 7, "upload-1", 100)
	if err != nil || created3 || id3 != id1 {
		t.Fatalf("after finish = %q created=%v err=%v, want %q created=false", id3, created3, err, id1)
	}
}

func TestStartOnceKeyReleasedAfterTTL(t *testing.T) {
	m, clock := newTestManager(Options{TTL: time.Minute})
	id1, _, err := m.StartOnce("persons", 1, "k", 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Finish(id1); err != nil {
		t.Fatal(err)
	}
	clock.Advance(2 * time.Minute)
	if removed := m.Purge(); removed != 1 {
		t.Fatalf("purge removed %d, want 1", removed)
	}
	if len(m.idem) != 0 {
		t.Fatalf("idem map not cleaned: %v", m.idem)
	}
	id2, created, err := m.StartOnce("persons", 1, "k", 10)
	if err != nil || !created || id2 == id1 {
		t.Fatalf("after TTL = %q created=%v err=%v", id2, created, err)
	}
}

func TestStartOnceEmptyKeyAlwaysCreates(t *testing.T) {
	m, _ := newTestManager(Options{})
	id1, created1, err := m.StartOnce("persons", 1, "", 0)
	if err != nil || !created1 {
		t.Fatalf("first = %q created=%v err=%v", id1, created1, err)
	}
	id2, created2, err := m.StartOnce("persons", 1, "", 0)
	if err != nil || !created2 || id2 == id1 {
		t.Fatalf("second = %q created=%v err=%v, want a new task", id2, created2, err)
	}
}

// 空幂等键只是退化成 Start，但启动失败时必须如实返回 created=false，
// 不能一边报错一边声称"新任务已创建"。
func TestStartOnceEmptyKeyReportsFailureAsNotCreated(t *testing.T) {
	m, _ := newTestManager(Options{MaxRunning: 1})
	if _, err := m.Start("persons", 1, 1); err != nil {
		t.Fatal(err)
	}
	id, created, err := m.StartOnce("persons", 1, "", 1)
	if !errors.Is(err, ErrTooManyRunning) {
		t.Fatalf("StartOnce = %q created=%v err=%v, want ErrTooManyRunning", id, created, err)
	}
	if created {
		t.Fatal("created = true on failed start")
	}
	if id != "" {
		t.Fatalf("id = %q, want empty on failed start", id)
	}
}

// 总量是业务算出来的真实行数，不能因为超过某个"人为上限"被静默改小，
// 否则 done 永远到不了 total，任务看起来永远跑不完。
func TestStartKeepsLargeTotal(t *testing.T) {
	m, _ := newTestManager(Options{})
	const total = 20_000_000
	id, err := m.Start("persons", 1, total)
	if err != nil {
		t.Fatal(err)
	}
	snap, ok := m.Lookup(id, 1)
	if !ok {
		t.Fatal("task missing")
	}
	if snap.Total != total {
		t.Fatalf("total = %d, want %d (must not be clamped)", snap.Total, total)
	}
	if err := m.Progress(id, total); err != nil {
		t.Fatal(err)
	}
	if snap, _ := m.Lookup(id, 1); snap.Percent() != 100 {
		t.Fatalf("percent = %d, want 100", snap.Percent())
	}
}

// Done*100 在 32 位 int 上会溢出；百分比必须在 int 范围内得到正确结果。
func TestPercentDoesNotOverflowOnLargeNumbers(t *testing.T) {
	cases := []struct {
		name  string
		total int
		done  int
		want  int
	}{
		{"almost done", 2_000_000_000, 1_999_999_999, 99},
		{"exactly done", 2_000_000_000, 2_000_000_000, 100},
		{"half", 2_000_000_000, 1_000_000_000, 50},
		{"nothing", 2_000_000_000, 0, 0},
		{"done beyond total", 2_000_000_000, 3, 0},
		{"done far beyond total", 1, int(^uint(0) >> 1), 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snap := Snapshot{Total: tc.total, Done: tc.done, Status: StatusRunning}
			if got := snap.Percent(); got != tc.want {
				t.Fatalf("Percent(%d/%d) = %d, want %d", tc.done, tc.total, got, tc.want)
			}
		})
	}
}
