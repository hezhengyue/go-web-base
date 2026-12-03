// Package logger centralises slog setup so every component logs in the same
// format. Production uses JSON; development uses human-readable text.
package logger

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"goweb/internal/platform/ctxutil"
)

// New builds the process logger writing to stdout only.
func New(appEnv string) *slog.Logger {
	return build(appEnv, os.Stdout)
}

// NewWithDir builds the process logger and also mirrors every line into
// <appDir>/data/logs/app-YYYYMMDD.log, one file per day. A service started
// from a shortcut, or a console window someone closed, would otherwise leave
// no trace at all. Failing to open the file only loses the file copy; stdout
// keeps working.
func NewWithDir(appEnv, appDir string) *slog.Logger {
	w := io.Writer(os.Stdout)
	if appDir != "" {
		dir := filepath.Join(appDir, "data", "logs")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			slog.New(slog.NewTextHandler(os.Stderr, nil)).
				Warn("log directory unavailable; logging to stdout only", "dir", dir, "error", err)
			return build(appEnv, w)
		}
		name := filepath.Join(dir, "app-"+time.Now().Format("20060102")+".log")
		f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			slog.New(slog.NewTextHandler(os.Stderr, nil)).
				Warn("log file unavailable; logging to stdout only", "file", name, "error", err)
			return build(appEnv, w)
		}
		// The handle stays open for the life of the process; writes are unbuffered
		// so each line reaches the disk immediately.
		w = io.MultiWriter(os.Stdout, f)
	}
	return build(appEnv, w)
}

// build assembles the slog handler for the given writer.
func build(appEnv string, w io.Writer) *slog.Logger {
	level := slog.LevelInfo
	if appEnv == "dev" {
		level = slog.LevelDebug
	}
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if appEnv == "production" {
		h = slog.NewJSONHandler(w, opts)
	} else {
		h = slog.NewTextHandler(w, opts)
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
