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

	"github.com/your-org/go-web-base/internal/platform/ctxutil"
	"github.com/your-org/go-web-base/internal/platform/safepath"
)

// New builds the process logger writing to stdout only.
func New(appEnv string) *slog.Logger {
	return build(appEnv, os.Stdout)
}

// NewWithDir builds the process logger and also mirrors every line into
// <appDir>/data/logs/app-YYYYMMDD.log. A new file starts each day and old logs
// are kept for 180 days. Failing to open the file only loses the file copy;
// stdout or the extra writers keep working.
func NewWithDir(appEnv, appDir string) *slog.Logger {
	return NewWithWriters(appEnv, appDir, os.Stdout)
}

// NewWithWriters is the shared builder for console and service mode: it opens
// the same daily file and writes to any extra sinks (stdout, system service
// log). The handler format is chosen exactly like New, so production service
// logs stay JSON instead of silently falling back to text.
func NewWithWriters(appEnv, appDir string, extra ...io.Writer) *slog.Logger {
	writers := make([]io.Writer, 0, len(extra)+1)
	writers = append(writers, extra...)
	if appDir != "" {
		dir := filepath.Join(appDir, "data", "logs")
		// 日志目录比数据库更早创建：data/ 被换成符号链接或目录联接时，
		// 这里会先在外面建一层 logs。数据库的检查再严也来不及，必须自己挡。
		// Dir 返回规范化路径，后续 MkdirAll/Chmod 都用它，保证检查和操作一致。
		if _, err := safepath.Dir(filepath.Join(appDir, "data"), "数据目录"); err != nil {
			slog.New(slog.NewTextHandler(os.Stderr, nil)).
				Warn("log directory unavailable; logging to other sinks only", "dir", dir, "error", err)
		} else if cleanLogs, err := safepath.Dir(dir, "日志目录"); err != nil {
			slog.New(slog.NewTextHandler(os.Stderr, nil)).
				Warn("log directory unavailable; logging to other sinks only", "dir", dir, "error", err)
		} else {
			dir = cleanLogs
			if err := os.MkdirAll(dir, 0o700); err != nil {
				slog.New(slog.NewTextHandler(os.Stderr, nil)).
					Warn("log directory unavailable; logging to other sinks only", "dir", dir, "error", err)
			} else if err := os.Chmod(dir, 0o700); err != nil {
				// MkdirAll 不会改动已存在目录的权限：旧版留下的 0755 日志目录
				// 必须显式收紧，否则其他本地用户可以预先放入同名日志文件。
				slog.New(slog.NewTextHandler(os.Stderr, nil)).
					Warn("log directory unavailable; logging to other sinks only", "dir", dir, "error", err)
			} else {
				dw, err := newDailyWriter(dir, logKeepDays)
				if err != nil {
					slog.New(slog.NewTextHandler(os.Stderr, nil)).
						Warn("log file unavailable; logging to other sinks only", "dir", dir, "error", err)
				} else {
					writers = append(writers, dw)
				}
			}
		}
	}
	if len(writers) == 0 {
		return build(appEnv, os.Stderr)
	}
	return build(appEnv, fanout(writers))
}

// fanout 像 io.MultiWriter 一样广播，但单个 sink 失败不会阻止后面的 sink。
// 服务模式下系统日志适配器可能返回错误；文件副本仍必须写进去。
type fanoutWriter []io.Writer

func fanout(writers []io.Writer) io.Writer {
	return fanoutWriter(writers)
}

func (w fanoutWriter) Write(p []byte) (int, error) {
	var firstErr error
	for _, dst := range w {
		if _, err := dst.Write(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return len(p), firstErr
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
