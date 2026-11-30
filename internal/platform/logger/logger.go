// Package logger centralises slog setup so every component logs in the same
// format. Production uses JSON; development uses human-readable text.
package logger

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"goweb/internal/platform/ctxutil"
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
	// Read the ID from the request context, not the raw header: the
	// middleware may have generated it server-side or rejected a spoofed one.
	// Logging the raw header would correlate unrelated requests and could
	// inject attacker-controlled content into structured logs.
	if id := ctxutil.RequestID(r.Context()); id != "" {
		attrs = append(attrs, "request_id", id)
	}
	if ip := ctxutil.ClientIP(r.Context()); ip != "" {
		attrs = append(attrs, "client_ip", ip)
	}
	log.Info("http request", attrs...)
}
