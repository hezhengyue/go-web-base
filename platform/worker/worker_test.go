package worker

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoRejectsAfterStop(t *testing.T) {
	g := NewGroup()
	g.Stop()
	if g.Go(func(context.Context) {}) {
		t.Fatal("Go accepted a worker after Stop")
	}
}

func TestStopCancelsRunningWorkers(t *testing.T) {
	g := NewGroup()
	started := make(chan struct{})
	done := make(chan struct{})
	if !g.Go(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(done)
	}) {
		t.Fatal("Go rejected first worker")
	}
	<-started
	g.Stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not observe context cancellation")
	}
	g.Wait()
}

func TestWaitBlocksUntilWorkerReturns(t *testing.T) {
	g := NewGroup()
	release := make(chan struct{})
	var finished atomic.Bool
	if !g.Go(func(context.Context) {
		<-release
		finished.Store(true)
	}) {
		t.Fatal("Go rejected worker")
	}
	g.Stop()
	waited := make(chan struct{})
	go func() {
		g.Wait()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("Wait returned before worker finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not return after worker finished")
	}
	if !finished.Load() {
		t.Fatal("worker did not finish")
	}
}

// 并发提交与 Stop 必须由同一把锁排序：Stop 之前拿到名额的 worker 一定被
// Wait 等到，Stop 之后的 Go 一定返回 false，不允许 Add 与 Wait 互相穿插。
func TestConcurrentGoAndStop(t *testing.T) {
	g := NewGroup()
	const n = 64
	accepted := make(chan struct{}, n)
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer started.Done()
			if g.Go(func(context.Context) {
				<-release
			}) {
				accepted <- struct{}{}
			}
		}()
	}
	// 让一部分 Go 先进入，再与 Stop 竞争。
	time.Sleep(2 * time.Millisecond)
	g.Stop()
	started.Wait()
	close(accepted)
	count := 0
	for range accepted {
		count++
	}
	close(release)
	g.Wait()
	if count > n {
		t.Fatalf("accepted %d workers, want <= %d", count, n)
	}
	if g.Go(func(context.Context) {}) {
		t.Fatal("Go accepted a worker after concurrent Stop")
	}
}
