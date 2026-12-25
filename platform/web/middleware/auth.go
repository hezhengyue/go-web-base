package middleware

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/session"
	"github.com/hezhengyue/go-web-base/platform/web/flash"
	"github.com/hezhengyue/go-web-base/platform/web/httpx"
)

// SessionLoad resolves the session cookie. Only a missing/expired session or
// a disabled user clears the cookie. Backend failures return 5xx and leave
// the user's cookie untouched.
func SessionLoad(sm *session.Manager, log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := sm.CookieToken(r)
			if token == "" {
				next.ServeHTTP(w, r.WithContext(ctxutil.WithSession(r.Context(), session.SessionInfo{})))
				return
			}
			info, err := sm.GetSession(r.Context(), token)
			switch {
			case err == nil && info.Status == "disabled":
				sm.ClearCookie(w)
				next.ServeHTTP(w, r.WithContext(ctxutil.WithSession(r.Context(), session.SessionInfo{})))
			case errors.Is(err, session.ErrSessionNotFound):
				sm.ClearCookie(w)
				next.ServeHTTP(w, r.WithContext(ctxutil.WithSession(r.Context(), session.SessionInfo{})))
			case err != nil:
				log.Error("session lookup failed", "error", err)
				httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
			default:
				// 一次性提示：读出来挂到 SessionInfo，同时立刻清 cookie，
				// 保证只展示一次（刷新页面不会重复出现）。
				info.Flash = flash.Take(r)
				if info.Flash != "" {
					flash.Clear(w, info.SecureCookie)
				}
				next.ServeHTTP(w, r.WithContext(ctxutil.WithSession(r.Context(), info)))
			}
		})
	}
}

// CSRF enforces the inner, session-bound token check for every state-changing
// method. POST /login is exempt because no session exists yet; the outer
// CrossOriginProtection still guards it (and the login form carries a form
// token for browser clients).
func CSRF(sm *session.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isSafeMethod(r.Method) || r.URL.Path == "/login" {
				next.ServeHTTP(w, r)
				return
			}
			s := ctxutil.Session(r.Context())
			if !s.Authenticated() {
				// 会话过期/被撤销时不能只回一个纯文本 403：htmx-config 把 4xx
				// 设为不 swap，用户提交后会「毫无反应」。HTMX 走 HX-Redirect，
				// 普通表单走 303 回登录页。
				redirectToLogin(w, r)
				return
			}
			token := r.Header.Get("X-CSRF-Token")
			if token == "" {
				var ok bool
				token, ok = formCSRFToken(w, r)
				if !ok {
					// 表单解析失败，响应已经写出。
					return
				}
			}
			if token == "" || !security.SecureEqual(token, s.CSRF) {
				http.Error(w, "拒绝访问：请求令牌无效", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// multipartCSRFMemory bounds how much of an upload is held in memory while the
// CSRF middleware reads the hidden _csrf field. File parts beyond this spill to
// disk; the standard library removes those temporary files when the request
// finishes.
const multipartCSRFMemory = 8 << 20

// formCSRFToken reads _csrf from the request body. multipart/form-data needs a
// separate parse: ParseForm does not read a multipart body, so the field would
// otherwise always look missing and every upload would be rejected with
// "请求令牌无效".
//
// ok is false when parsing failed and an error response was already written.
func formCSRFToken(w http.ResponseWriter, r *http.Request) (token string, ok bool) {
	if httpx.IsMultipartForm(r) {
		if !httpx.ParseMultipartForm(w, r, multipartCSRFMemory) {
			return "", false
		}
		if r.MultipartForm != nil {
			if vs := r.MultipartForm.Value["_csrf"]; len(vs) > 0 {
				return vs[0], true
			}
		}
		return "", true
	}
	if !httpx.ParseForm(w, r) {
		return "", false
	}
	return r.PostFormValue("_csrf"), true
}

func isSafeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// RequireAdmin 只放行登录且持有内置超级管理员角色的账号。
//
// 角色与权限的定义属于系统安全配置：能改角色权限的人就能给自己造一个全
// 权限角色；系统备份包含数据库、媒体与证书，属于同一信任级别。所以这里不
// 给普通管理员任何入口，也不注册 roles:write、backup:write 之类的权限点。
// 普通管理员只能在用户管理里分配"现有的、不高于自己"的角色。
func RequireAdmin(sm *session.Manager, rec *audit.Recorder) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := ctxutil.Session(r.Context())
			if !s.Authenticated() || s.Status != "active" {
				if !s.Authenticated() {
					redirectToLogin(w, r)
				} else {
					sm.ClearCookie(w)
					redirectToLogin(w, r)
				}
				return
			}
			if s.MustChangePassword && !passwordChangeAllowed(r.URL.Path) {
				if httpx.IsHTMX(r) {
					w.Header().Set("HX-Redirect", "/account")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				http.Redirect(w, r, "/account", http.StatusSeeOther)
				return
			}
			if !s.IsAdmin() {
				if rec != nil {
					_ = rec.Record(r.Context(), audit.Event{
						EventType: audit.EventAuthorization, Module: "auth", Action: "access",
						Outcome: audit.OutcomeFailure, ActorID: s.UserID, ActorName: s.Username,
						TargetType: "route", TargetID: r.URL.Path, UserAgent: r.UserAgent(),
					})
				}
				denyForbidden(w, r, "该功能仅超级管理员可用")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Require blocks anonymous users, disabled users, users who must change their
// password, and users lacking the given permission.
func Require(sm *session.Manager, rec *audit.Recorder, permission string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s := ctxutil.Session(r.Context())
			if !s.Authenticated() || s.Status != "active" {
				if !s.Authenticated() {
					redirectToLogin(w, r)
				} else {
					sm.ClearCookie(w)
					redirectToLogin(w, r)
				}
				return
			}
			if s.MustChangePassword && !passwordChangeAllowed(r.URL.Path) {
				if httpx.IsHTMX(r) {
					w.Header().Set("HX-Redirect", "/account")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				http.Redirect(w, r, "/account", http.StatusSeeOther)
				return
			}
			if permission != "" && !s.HasPermission(permission) {
				if rec != nil {
					_ = rec.Record(r.Context(), audit.Event{
						EventType: audit.EventAuthorization, Module: "auth", Action: "access",
						Outcome: audit.OutcomeFailure, ActorID: s.UserID, ActorName: s.Username,
						TargetType: "route", TargetID: r.URL.Path, UserAgent: r.UserAgent(),
					})
				}
				denyForbidden(w, r, "无权访问该页面")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Static assets are mounted on the root mux, outside this middleware chain,
// so they never reach passwordChangeAllowed.
// 强制改密期间只放行个人中心和退出登录。
func passwordChangeAllowed(path string) bool {
	switch path {
	case "/account", "/account/password", "/logout":
		return true
	default:
		return false
	}
}

// denyForbidden 写权限不足的 403。htmx-config 把 4xx 设为不 swap，光靠
// httpx.Error 返回的错误片段永远进不了 DOM；HX-Trigger 在 responseHandling
// 之前处理，所以补一条 Toast 让 HTMX 请求也能看到失败原因，不切换页面。
func denyForbidden(w http.ResponseWriter, r *http.Request, message string) {
	if httpx.IsHTMX(r) {
		// 越权属于需要人工处理的错误，提示常驻不自动消失。
		httpx.Toast(w, message, "error", 0)
	}
	httpx.Error(w, r, http.StatusForbidden, message)
}

func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
