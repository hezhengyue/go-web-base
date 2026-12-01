package middleware

import (
	"errors"
	"log/slog"
	"net/http"

	"goweb/internal/platform/audit"
	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/security"
	"goweb/internal/platform/session"
	"goweb/internal/web/httpx"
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
				httpx.Error(w, r, http.StatusServiceUnavailable, "service temporarily unavailable")
			default:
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
				http.Error(w, "forbidden: missing session", http.StatusForbidden)
				return
			}
			token := r.Header.Get("X-CSRF-Token")
			if token == "" {
				if !httpx.ParseForm(w, r) {
					return
				}
				token = r.PostFormValue("_csrf")
			}
			if token == "" || !security.SecureEqual(token, s.CSRF) {
				http.Error(w, "forbidden: invalid csrf token", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func isSafeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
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
					w.Header().Set("HX-Redirect", "/change-password")
					w.WriteHeader(http.StatusForbidden)
					return
				}
				http.Redirect(w, r, "/change-password", http.StatusSeeOther)
				return
			}
			if permission != "" && !s.HasPermission(permission) {
				if rec != nil {
					_ = rec.Record(r.Context(), audit.Event{
						EventType: "authorization", Module: "auth", Action: "access",
						Outcome: "failure", ActorID: s.UserID, ActorName: s.Username,
						TargetType: "route", TargetID: r.URL.Path, UserAgent: r.UserAgent(),
					})
				}
				httpx.Error(w, r, http.StatusForbidden, "forbidden")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Static assets are mounted on the root mux, outside this middleware chain,
// so they never reach passwordChangeAllowed.
func passwordChangeAllowed(path string) bool {
	return path == "/change-password" || path == "/logout"
}

func redirectToLogin(w http.ResponseWriter, r *http.Request) {
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
