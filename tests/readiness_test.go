package tests

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/internal/app"
)

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestRuntimeWaitReadyAfterListenerBind(t *testing.T) {
	cfg := loadTestConfig(t)
	cfg.Addr = "127.0.0.1:0"
	rt, err := app.Open(cfg, quietLogger(), true)
	if err != nil {
		t.Fatalf("open runtime: %v", err)
	}
	defer rt.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- rt.Run(ctx) }()

	readyCtx, readyCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readyCancel()
	if err := rt.WaitReady(readyCtx); err != nil {
		t.Fatalf("runtime did not become ready: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runtime shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runtime did not stop")
	}
}

func TestRuntimeWaitReadyReturnsListenError(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve port: %v", err)
	}
	defer occupied.Close()

	cfg := loadTestConfig(t)
	cfg.Addr = occupied.Addr().String()
	rt, err := app.Open(cfg, quietLogger(), true)
	if err != nil {
		t.Fatalf("open runtime: %v", err)
	}
	defer rt.Close()

	done := make(chan error, 1)
	go func() { done <- rt.Run(context.Background()) }()
	readyCtx, readyCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readyCancel()
	if err := rt.WaitReady(readyCtx); err == nil {
		t.Fatal("occupied port unexpectedly reported ready")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("runtime did not return after listen failure")
	}
}
