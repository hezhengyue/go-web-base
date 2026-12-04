// Package middleware contains the HTTP middleware chain used by the router.
package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"goweb/internal/platform/logger"
	"goweb/internal/web/httpx"
)

// Chain applies middlewares in order: the first entry is the outermost.
func Chain(h http.Handler, mws ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// RequestLogger logs one line per request and owns the statusRecorder so the
// recovery middleware can see whether headers were committed.
func RequestLogger(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sr := newStatusRecorder(w)
			start := time.Now()
			next.ServeHTTP(sr, r)
			logger.Request(log, r, sr.Status(), sr.Bytes(), time.Since(start))
		})
	}
}

// Recover converts a panic into a clean 500 only when nothing has been
// committed yet. After headers are sent it logs the panic and stops.
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				sr, ok := w.(*statusRecorder)
				log.Error("panic in handler", "panic", v, "path", r.URL.Path,
					"committed", ok && sr.Committed())
				if ok && sr.Committed() {
					return
				}
				for _, h := range []string{"HX-Retarget", "HX-Reswap", "HX-Redirect", "Location"} {
					w.Header().Del(h)
				}
				httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// RequestTimeout bounds route-level context execution. It is distinct from
// the http.Server connection timeouts (read/write/idle) configured in app.Run.
func RequestTimeout(d time.Duration) func(http.Handler) http.Handler {
	return timeoutFor(d)
}

// RequestTimeoutWithUpload gives the declared upload routes a longer deadline
// than ordinary forms. A 2 MiB logo plus multipart framing on a slow link can
// legitimately exceed the 10-second form budget, while other requests should
// still be cut off early. Paths are supplied by the route assembly and must
// match MaxBody's list.
func RequestTimeoutWithUpload(normal, upload time.Duration, uploadPaths ...string) func(http.Handler) http.Handler {
	paths := uploadPathSet(uploadPaths)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d := normal
			if isUploadRequest(r, paths) {
				d = upload
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func timeoutFor(d time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// UploadBodyLimit bounds requests that carry a file. The general limit (1 MiB)
// is sized for ordinary forms; a 2 MiB logo plus multipart framing needs a bit
// more. Keeping it well below the old 32 MiB avoids a slow upload being cut by
// the request/response timeout before the last byte arrives.
// Handlers still enforce their own smaller, per-file limits.
const UploadBodyLimit = 3 << 20

// uploadPathSet 把路由层传入的上传路径做成精确匹配集合。不要把「所有
// multipart 请求」都放宽：CSRF 中间件会在 RBAC 之前解析 multipart，任意已
// 登录账号都能用不存在的路径触发大请求体解析。
func uploadPathSet(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, path := range paths {
		if path != "" {
			set[path] = true
		}
	}
	return set
}

// MaxBody wraps the request body with a hard size limit. Requests to the
// declared upload routes get UploadBodyLimit; handlers still enforce their own
// smaller, per-file limits.
func MaxBody(limit int64, uploadPaths ...string) func(http.Handler) http.Handler {
	paths := uploadPathSet(uploadPaths)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := limit
			if isUploadRequest(r, paths) {
				n = UploadBodyLimit
			}
			r.Body = http.MaxBytesReader(w, r.Body, n)
			next.ServeHTTP(w, r)
		})
	}
}

// isUploadRequest decides whether this request targets a declared upload
// route. Only an exact POST with multipart body is widened; a future upload
// endpoint must be added to the route assembly explicitly.
func isUploadRequest(r *http.Request, paths map[string]bool) bool {
	if r.Method != http.MethodPost || !paths[r.URL.Path] {
		return false
	}
	return strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data")
}

// SecurityHeaders sets baseline response headers and a CSP that needs no
// inline script: htmx receives its CSRF header through hx-headers on <body>.
// HSTS is only emitted when cookies are Secure, i.e. the deployment is
// expected to be reached over HTTPS; sending it over plain HTTP is ignored
// by browsers but would be misleading for local development.
func SecurityHeaders(cookieSecure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Content-Security-Policy",
				// img-src allows data: because previews are FileReader data
				// URLs; without it the browser silently refuses to render them.
				"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
					"img-src 'self' data: blob:; "+
					"form-action 'self'; frame-ancestors 'none'; base-uri 'self'")
			if cookieSecure {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}
