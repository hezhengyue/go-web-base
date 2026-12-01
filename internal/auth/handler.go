// Package auth implements login, logout and the anonymous login-form token.
package auth

import (
	"database/sql"
	"log/slog"
	"net/http"
	"strconv"

	"goweb/internal/config"
	"goweb/internal/platform/audit"
	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/dberr"
	"goweb/internal/platform/security"
	"goweb/internal/platform/session"
	"goweb/internal/store"
	"goweb/internal/web/components"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
	"goweb/internal/web/middleware"
)

// dummyPasswordHash keeps failed logins on the same bcrypt path regardless of
// whether the username exists or the account is disabled, so response timing
// cannot be used to enumerate users.
var dummyPasswordHash = func() string {
	hash, err := security.HashPassword("login-timing-dummy-password")
	if err != nil {
		panic(err)
	}
	return hash
}()

// Handler owns the authentication routes.
type Handler struct {
	db      *sql.DB
	q       store.Querier
	sm      *session.Manager
	rec     *audit.Recorder
	limiter *middleware.BoundedLimiter
	cfg     config.Config
	log     *slog.Logger
}

// New builds the auth handler.
func New(db *sql.DB, q store.Querier, sm *session.Manager, rec *audit.Recorder,
	limiter *middleware.BoundedLimiter, cfg config.Config, log *slog.Logger) *Handler {
	return &Handler{db: db, q: q, sm: sm, rec: rec, limiter: limiter, cfg: cfg, log: log}
}

// Routes returns the auth sub-router.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", h.form)
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("POST /logout", h.logout)
	return mux
}

func (h *Handler) loginCookieName() string {
	if h.cfg.CookieSecure {
		return "__Host-goweb_login_csrf"
	}
	return "goweb_login_csrf"
}

// form issues an anonymous double-submit token for the login form. The outer
// CrossOriginProtection also guards the POST.
func (h *Handler) form(w http.ResponseWriter, r *http.Request) {
	token, err := security.NewCSRFToken()
	if err != nil {
		h.log.Error("login csrf generation", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "internal server error")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: h.loginCookieName(), Value: token, Path: "/", HttpOnly: true,
		Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	if err := httpx.RenderOr500(w, r, http.StatusOK, layouts.Layout("Sign in", session.SessionInfo{}, Login(token, ""))); err != nil {
		h.log.Error("render login", "error", err)
	}
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	cookie, err := r.Cookie(h.loginCookieName())
	if err != nil || !security.SecureEqual(cookie.Value, r.PostFormValue("_csrf")) {
		http.Error(w, "forbidden: invalid login token", http.StatusForbidden)
		return
	}
	username := security.NormaliseUsername(r.PostFormValue("username"))
	password := r.PostFormValue("password")
	ip := ctxutil.ClientIP(r.Context())
	if !h.limiter.Allow(ip + "|" + username) {
		http.Error(w, "too many login attempts", http.StatusTooManyRequests)
		return
	}

	user, err := h.q.GetUserByUsername(r.Context(), username)
	failed := func(reason string) {
		_ = h.rec.Record(r.Context(), audit.Event{
			EventType: "authentication", Module: "auth", Action: "login", Outcome: "failure",
			ActorName: username, IP: ip, UserAgent: r.UserAgent(), TargetType: "user",
			TargetID: username, Detail: map[string]any{"error": reason},
		})
		message := "invalid username or password"
		if httpx.IsHTMX(r) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = components.Errors(message).Render(r.Context(), w)
			return
		}
		httpx.Error(w, r, http.StatusUnprocessableEntity, message)
	}
	if err != nil {
		if dberr.IsNotFound(err) {
			_ = security.VerifyPassword(dummyPasswordHash, password)
			failed("invalid credentials")
		} else {
			h.log.Error("login lookup", "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "service temporarily unavailable")
		}
		return
	}
	// Disabled accounts must not take a cheaper path than unknown users.
	if user.Status != "active" {
		_ = security.VerifyPassword(dummyPasswordHash, password)
		failed("invalid credentials")
		return
	}
	if !security.VerifyPassword(user.PasswordHash, password) {
		failed("invalid credentials")
		return
	}

	token, _, err := h.sm.Create(r.Context(), user.ID, ip, r.UserAgent())
	if err != nil {
		h.log.Error("login session", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "internal server error")
		return
	}
	h.sm.SetCookie(w, token)
	// The anonymous login token is single-use; expire it once a session exists.
	http.SetCookie(w, &http.Cookie{
		Name: h.loginCookieName(), Value: "", Path: "/", HttpOnly: true,
		Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	_ = h.rec.Record(r.Context(), audit.Event{
		EventType: "authentication", Module: "auth", Action: "login", Outcome: "success",
		ActorID: user.ID, ActorName: user.Username, IP: ip, UserAgent: r.UserAgent(),
		TargetType: "user", TargetID: strconv.FormatInt(user.ID, 10),
	})
	target := "/dashboard"
	if user.MustChangePassword != 0 {
		target = "/change-password"
	}
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	if s.Authenticated() {
		_ = h.rec.Record(r.Context(), audit.Event{
			EventType: "authentication", Module: "auth", Action: "logout", Outcome: "success",
			ActorID: s.UserID, ActorName: s.Username, IP: ctxutil.ClientIP(r.Context()),
			UserAgent: r.UserAgent(), TargetType: "user", TargetID: strconv.FormatInt(s.UserID, 10),
		})
	}
	if err := h.sm.Revoke(r.Context(), h.sm.CookieToken(r)); err != nil {
		h.log.Error("logout revoke", "error", err)
	}
	h.sm.ClearCookie(w)
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
