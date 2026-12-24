// Package middleware contains the HTTP middleware chain used by the router.
package middleware

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/your-org/go-web-base/internal/platform/logger"
	"github.com/your-org/go-web-base/internal/web/httpx"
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

// RequestTimeoutWithUpload gives declared upload routes a longer deadline
// than ordinary forms. 每条 UploadRoute 可以有自己的 Timeout；没写时用
// upload 参数。
//
// 它只给 request context 设置截止时间：handler 必须检查
// r.Context().Done() / ctx.Done()（或把 ctx 传给数据库、IO）才会提前退出；
// 不检查 context 的 handler 不会被强制终止，超时后仍会跑完。需要硬性
// 断开慢连接时依赖 http.Server.ReadTimeout / WriteTimeout——连接层超时
// 与本中间件相互独立，不能互相替代。
//
// policy 必须与 MaxBody 使用同一个实例，保证"体积放宽"和"超时放宽"
// 命中的是同一批请求。
func RequestTimeoutWithUpload(normal, upload time.Duration, policy *UploadPolicy) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d := normal
			if route, ok := policy.Match(r); ok {
				d = upload
				if route.Timeout > 0 {
					d = route.Timeout
				}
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

// MaxBody wraps the request body with a hard size limit. 普通请求用 limit；
// 命中 UploadPolicy 的 POST + multipart 请求用该路由自己的 MaxBytes
// （图片上传、CSV 导入差一个数量级，不能共用同一个数字）。handlers 仍然
// 要自校验单文件大小，这里只是第一道闸。
func MaxBody(limit int64, policy *UploadPolicy) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := limit
			if route, ok := policy.Match(r); ok && route.MaxBytes > 0 {
				n = route.MaxBytes
			}
			r.Body = http.MaxBytesReader(w, r.Body, n)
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
				// img-src allows data: because previews are FileReader data
				// URLs; without it the browser silently refuses to render them.
				"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
					"img-src 'self' data: blob:; "+
					"form-action 'self'; frame-ancestors 'none'; base-uri 'self'")
			if cookieSecure {
				// 不默认加 includeSubDomains：通用模板不能替部署方决定
				// 整个域名体系都强制 HTTPS，子域名未配证书时会被直接锁死。
				// 确认所有子域都支持 HTTPS 的部署方可以自行在反向代理上追加。
				h.Set("Strict-Transport-Security", "max-age=31536000")
			}
			next.ServeHTTP(w, r)
		})
	}
}
