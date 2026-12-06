package media

import (
	"sync"
	"testing"
	"time"
)

func TestMutateIsExclusive(t *testing.T) {
	c := NewCoordinator()
	started := make(chan struct{})
	release := make(chan struct{})
	firstDone := make(chan struct{})
	go func() {
		_ = c.Mutate(func() error {
			close(started)
			<-release
			return nil
		})
		close(firstDone)
	}()
	<-started

	secondRan := make(chan struct{})
	go func() {
		_ = c.Mutate(func() error {
			close(secondRan)
			return nil
		})
	}()
	select {
	case <-secondRan:
		t.Fatal("second mutation ran concurrently")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	<-firstDone
	select {
	case <-secondRan:
	case <-time.After(2 * time.Second):
		t.Fatal("second mutation did not run after the first")
	}
}

// Snapshot 持读锁期间，媒体变更必须等待；否则数据库快照和媒体集合会错位。
func TestSnapshotBlocksMutation(t *testing.T) {
	c := NewCoordinator()
	started := make(chan struct{})
	release := make(chan struct{})
	snapshotDone := make(chan struct{})
	go func() {
		_ = c.Snapshot(func() error {
			close(started)
			<-release
			return nil
		})
		close(snapshotDone)
	}()
	<-started

	mutated := make(chan struct{})
	go func() {
		_ = c.Mutate(func() error {
			close(mutated)
			return nil
		})
	}()
	select {
	case <-mutated:
		t.Fatal("mutation ran while a snapshot was in progress")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	<-snapshotDone
	select {
	case <-mutated:
	case <-time.After(2 * time.Second):
		t.Fatal("mutation did not run after the snapshot")
	}
}

func TestConcurrentSnapshotsShareAccess(t *testing.T) {
	c := NewCoordinator()
	var wg sync.WaitGroup
	release := make(chan struct{})
	entered := make(chan struct{}, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.Snapshot(func() error {
				entered <- struct{}{}
				<-release
				return nil
			})
		}()
	}
	// 四个 Snapshot 都应同时进入；若误用互斥锁，这里只会进入一个。
	for i := 0; i < 4; i++ {
		select {
		case <-entered:
		case <-time.After(500 * time.Millisecond):
			t.Fatalf("only %d concurrent snapshots entered the shared lock", i)
		}
	}
	close(release)
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("concurrent snapshots did not finish")
	}
}
