// Package worker owns the lifecycle of background goroutines that touch the
// database. It is deliberately small: jobs.Manager tracks progress and results,
// while Group only decides whether a worker may start, cancels it on shutdown,
// and lets the caller wait before closing the database.
package worker

import (
	"context"
	"sync"
)

// Runner is the injection point business modules use instead of launching bare
// goroutines. Go returns false once Stop has been called; callers must refuse
// the task rather than falling back to `go fn()`.
type Runner interface {
	Go(fn func(context.Context)) bool
}

// Group is a process-wide worker lifecycle. The zero value is not usable; call
// NewGroup. Wait must only be called after Stop (the normal shutdown sequence),
// which guarantees no Add can race with Wait.
type Group struct {
	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
	ctx      context.Context
	cancel   context.CancelFunc
}

// NewGroup creates a group whose workers share one cancellable context.
func NewGroup() *Group {
	ctx, cancel := context.WithCancel(context.Background())
	return &Group{ctx: ctx, cancel: cancel}
}

// Go registers and starts one worker. It returns false after Stop, and also
// for a nil function (a programming error that must not become a panic in a
// request handler). The WaitGroup Add happens under the same lock as the
// stopping check, so a concurrent Stop cannot let a new worker slip in after
// shutdown begins.
func (g *Group) Go(fn func(context.Context)) bool {
	if fn == nil {
		return false
	}
	g.mu.Lock()
	if g.stopping {
		g.mu.Unlock()
		return false
	}
	g.wg.Add(1)
	g.mu.Unlock()
	go func() {
		defer g.wg.Done()
		fn(g.ctx)
	}()
	return true
}

// Stop closes the group to new workers and cancels the shared context. It is
// safe to call more than once.
func (g *Group) Stop() {
	g.mu.Lock()
	if g.stopping {
		g.mu.Unlock()
		return
	}
	g.stopping = true
	g.mu.Unlock()
	g.cancel()
}

// Wait blocks until every worker accepted before Stop has returned.
func (g *Group) Wait() { g.wg.Wait() }
