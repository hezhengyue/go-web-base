package app

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/platform/worker"
)

// 收到停止信号时 runCtx 会立刻 Done。若 BaseContext 返回 runCtx，所有在途
// 请求的 context 会在 Shutdown 之前被取消，写事务报 5xx。这里用一个被
// channel 卡住的真实请求验证：停机信号到达后请求仍能正常完成。
func TestRunKeepsInflightRequestContextAlive(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "shutdown.db")
	cfg := config.Config{
		DBPath:          dbPath,
		DBDSN:           config.SQLiteDSN(dbPath),
		ConnTimeout:     5 * time.Second,
		ShutdownTimeout: 5 * time.Second,
	}
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}

	// Run 自己绑定端口，先探测一个空闲地址再交给它。
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	cfg.Addr = addr

	started := make(chan struct{})
	proceed := make(chan struct{})
	var once sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-proceed
		if err := r.Context().Err(); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("completed"))
	})

	rt := &Runtime{
		cfg:     cfg,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		db:      db,
		handler: handler,
		readyCh: make(chan error, 1),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(ctx) }()

	readyCtx, readyCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer readyCancel()
	if err := rt.WaitReady(readyCtx); err != nil {
		t.Fatalf("server never became ready: %v", err)
	}

	type result struct {
		code int
		body string
		err  error
	}
	respCh := make(chan result, 1)
	client := &http.Client{Timeout: 5 * time.Second}
	go func() {
		resp, err := client.Get("http://" + addr + "/")
		if err != nil {
			respCh <- result{err: err}
			return
		}
		defer resp.Body.Close()
		buf := make([]byte, 64)
		n, _ := resp.Body.Read(buf)
		respCh <- result{code: resp.StatusCode, body: string(buf[:n])}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight handler was never reached")
	}

	// 触发停机；修复前这一步会连带取消请求的 context。
	cancel()
	close(proceed)

	select {
	case got := <-respCh:
		if got.err != nil {
			t.Fatalf("in-flight request failed: %v", got.err)
		}
		if got.code != http.StatusOK || got.body != "completed" {
			t.Fatalf("shutdown cancelled an in-flight request: status=%d body=%q", got.code, got.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight request did not finish")
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned an error after graceful shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
}

// Close 必须先停 worker、等它退出，再关数据库；否则 worker 收尾时的最后一次
// 查询会打到已经释放的连接上。
func TestCloseWaitsForWorkersBeforeClosingDB(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	g := worker.NewGroup()
	rt := &Runtime{db: db, workers: g}
	started := make(chan struct{})
	cancelled := make(chan struct{})
	release := make(chan struct{})
	workerErr := make(chan error, 1)
	if !g.Go(func(ctx context.Context) {
		close(started)
		<-ctx.Done()
		close(cancelled)
		<-release
		workerErr <- db.Ping()
	}) {
		t.Fatal("worker was not accepted")
	}
	<-started

	closed := make(chan error, 1)
	go func() { closed <- rt.Close() }()
	<-cancelled
	select {
	case <-closed:
		t.Fatal("Close returned before the worker exited")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return")
	}
	if err := <-workerErr; err != nil {
		t.Fatalf("worker saw a closed database: %v", err)
	}
}
