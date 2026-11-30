// Package logger centralises slog setup so every component logs in the same
// format. Production uses JSON; development uses human-readable text.
package logger

import (
	"log/slog"
	"net/http"
	"os"
	"time"
)

// New builds the process logger.
func New(appEnv string) *slog.Logger {
	level := slog.LevelInfo
	if appEnv == "dev" {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if appEnv == "production" {
		h = slog.NewJSONHandler(os.Stdout, opts)
	} else {
		h = slog.NewTextHandler(os.Stdout, opts)
	}
	return slog.New(h).With("app", "goweb", "env", appEnv)
}

// Request emits one structured line per HTTP request. It is called by the
// logging middleware after the response has completed.
func Request(log *slog.Logger, r *http.Request, status, written int, dur time.Duration) {
	attrs := []any{
		"method", r.Method,
		"path", r.URL.Path,
		"status", status,
		"bytes", written,
		"duration_ms", dur.Milliseconds(),
	}
	if id := r.Header.Get("X-Request-ID"); id != "" {
		attrs = append(attrs, "request_id", id)
	}
	log.Info("http request", attrs...)
}
