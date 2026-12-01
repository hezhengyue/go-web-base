// Package middleware contains the HTTP middleware chain used by the router.
package middleware

import (
	"context"
	"log/slog"
	"net/http"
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
				httpx.Error(w, r, http.StatusInternalServerError, "internal server error")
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

// MaxBody wraps the request body with a hard size limit.
func MaxBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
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
				"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
					"form-action 'self'; frame-ancestors 'none'; base-uri 'self'")
			if cookieSecure {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	}
}
