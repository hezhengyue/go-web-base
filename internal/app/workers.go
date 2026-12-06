package app

import (
	"context"
	"sync"
)

// workerGroup 是进程级后台任务的生命周期管理：注册正在运行的 worker，
// 停止时先拒绝新任务，再取消正在执行的任务的 context，最后等待它们退出。
// 它很薄，不引入消息队列，也不把 jobs 变成持久化任务系统。
type workerGroup struct {
	mu       sync.Mutex
	stopping bool
	wg       sync.WaitGroup
	ctx      context.Context
	cancel   context.CancelFunc
}

func newWorkerGroup() *workerGroup {
	ctx, cancel := context.WithCancel(context.Background())
	return &workerGroup{ctx: ctx, cancel: cancel}
}

// Go 注册并启动一个后台 worker。已停止时返回 false，调用方必须拒绝启动，
// 而不是退回裸 `go`。
func (g *workerGroup) Go(fn func(context.Context)) bool {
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

// Stop 停止接收新 worker，并取消所有正在执行的 worker 的 context。
func (g *workerGroup) Stop() {
	g.mu.Lock()
	g.stopping = true
	g.mu.Unlock()
	g.cancel()
}

// Wait 阻塞直到所有已注册的 worker 退出。
func (g *workerGroup) Wait() { g.wg.Wait() }
