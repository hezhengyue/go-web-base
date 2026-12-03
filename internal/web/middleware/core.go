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
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// UploadBodyLimit bounds requests that carry a file. The general limit (1 MiB)
// is sized for ordinary forms; an 8 MiB CSV or a base64-encoded image (base64
// inflates the payload by ~35%) would be rejected before the handler runs.
// Handlers still enforce their own smaller, per-file limits.
const UploadBodyLimit = 32 << 20

// MaxBody wraps the request body with a hard size limit. Requests that look
// like a file upload get UploadBodyLimit instead of the general limit; their
// handlers still enforce their own smaller, per-file limits.
func MaxBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := limit
			if isUploadRequest(r) {
				n = UploadBodyLimit
			}
			r.Body = http.MaxBytesReader(w, r.Body, n)
			next.ServeHTTP(w, r)
		})
	}
}

// isUploadRequest decides whether the general limit is too small for this
// request. The check is deliberately generic — no route list — so a new upload
// form works without touching the middleware: only multipart/form-data gets the
// larger cap.
//
// 刻意不按 Content-Length 放宽非 multipart 请求：urlencoded 正文会被
// ParseForm 整个读进内存，把上限从 1 MiB 抬到 32 MiB 等于给了一个内存放大
// 的入口。将来真有 base64/JSON 上传接口，再针对那条路由单独放宽。
func isUploadRequest(r *http.Request) bool {
	if r.Method != http.MethodPost {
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
