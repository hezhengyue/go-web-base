// Package auth implements login, logout and the anonymous login-form token.
package auth

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/audit"
	"github.com/your-org/go-web-base/internal/platform/ctxutil"
	"github.com/your-org/go-web-base/internal/platform/dberr"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/platform/session"
	"github.com/your-org/go-web-base/internal/platform/settings"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/web/applayout"
	"github.com/your-org/go-web-base/internal/web/httpx"
	"github.com/your-org/go-web-base/internal/web/middleware"
	"github.com/your-org/go-web-base/internal/web/routes"
	"github.com/your-org/go-web-base/webui/components"
)

// dummyPasswordHash keeps failed logins on the same bcrypt path regardless of
// whether the username exists or the account is disabled, so response timing
// cannot be used to enumerate users.
var dummyPasswordHash = func() string {
	hash, err := security.HashPassword("Login-Timing-Dummy-Password-1")
	if err != nil {
		panic(err)
	}
	return hash
}()

// Handler owns the authentication routes.
type Handler struct {
	db      *sql.DB
	q       *store.Queries
	sm      *session.Manager
	rec     *audit.Recorder
	st      *settings.Store
	limiter *middleware.BoundedLimiter
	cfg     config.Config
	log     *slog.Logger
}

// New builds the auth handler.
func New(db *sql.DB, q *store.Queries, sm *session.Manager, rec *audit.Recorder,
	st *settings.Store, limiter *middleware.BoundedLimiter, cfg config.Config, log *slog.Logger) *Handler {
	return &Handler{db: db, q: q, sm: sm, rec: rec, st: st, limiter: limiter, cfg: cfg, log: log}
}

// Routes returns the auth sub-router.
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /login", h.form)
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("POST /logout", h.logout)
	return mux
}

// loginCookieName 带上实例端口：同一台机器跑多个实例时，登录页的匿名
// CSRF Cookie 也不会互相覆盖（Cookie 不分端口）。
func (h *Handler) loginCookieName() string {
	suffix := ""
	if _, port, err := net.SplitHostPort(h.cfg.Addr); err == nil && port != "" {
		suffix = "_" + port
	}
	if h.cfg.CookieSecure {
		return "__Host-goweb_login_csrf" + suffix
	}
	return "goweb_login_csrf" + suffix
}

// form issues an anonymous double-submit token for the login form. The outer
// CrossOriginProtection also guards the POST.
func (h *Handler) form(w http.ResponseWriter, r *http.Request) {
	token, err := security.NewCSRFToken()
	if err != nil {
		h.log.Error("login csrf generation", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: h.loginCookieName(), Value: token, Path: "/", HttpOnly: true,
		Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: 600,
	})
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page("登录", r.URL.Path, session.SessionInfo{}, Login(token, ""))); err != nil {
		h.log.Error("render login", "error", err)
	}
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	cookie, err := r.Cookie(h.loginCookieName())
	if err != nil || !security.SecureEqual(cookie.Value, r.PostFormValue("_csrf")) {
		http.Error(w, "拒绝访问：登录令牌无效", http.StatusForbidden)
		return
	}
	username := security.NormaliseUsername(r.PostFormValue("username"))
	password := r.PostFormValue("password")
	ip := ctxutil.ClientIP(r.Context())
	// 先校验格式再进限流：限流键是 ip|username，未校验时用户名长度不受控，
	// 既能把桶内存撑大，也会让攻击者用超长串绕过针对真实账号的计数。
	// 格式错误直接拒绝，不查库、不算密码，也不写审计（没有可追溯的主体）。
	if err := security.ValidateUsername(username); err != nil {
		message := err.Error()
		if httpx.IsHTMX(r) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = components.Errors(message).Render(r.Context(), w)
			return
		}
		httpx.Error(w, r, http.StatusUnprocessableEntity, message)
		return
	}
	// IP 白名单是系统边界：不通过就不查账号、不验密码，也不计入失败次数，
	// 否则攻击者能从任意地址把某个账号锁掉。
	if whitelist := h.st.LoginIPWhitelist(); strings.TrimSpace(whitelist) != "" {
		allowed, err := security.IPAllowed(ip, whitelist)
		if err != nil {
			h.log.Error("parse login whitelist", "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "登录策略配置异常，请联系管理员")
			return
		}
		if !allowed {
			if err := h.rec.Record(r.Context(), audit.Event{
				EventType: audit.EventSecurity, Module: "auth", Action: "login_blocked", Outcome: audit.OutcomeFailure,
				ActorName: username, IP: ip, UserAgent: r.UserAgent(), TargetType: "user",
				TargetID: username, TargetName: username,
				Detail: map[string]any{"error": "ip not in whitelist"},
			}); err != nil {
				h.log.Error("audit blocked login", "error", err, "username", username)
			}
			h.rejectLogin(w, r, "当前 IP 不在登录白名单内，无法登录")
			return
		}
	}
	if !h.limiter.Allow(ip + "|" + username) {
		http.Error(w, "登录尝试过于频繁，请稍后再试", http.StatusTooManyRequests)
		return
	}

	user, err := h.q.GetUserByUsername(r.Context(), username)
	failed := func(reason string) {
		// 审计写失败不阻断登录流程（审计库临时故障不该让所有人登不进来），
		// 但必须留下错误日志，否则"审计缺失"会完全无声。
		if err := h.rec.Record(r.Context(), audit.Event{
			EventType: audit.EventAuthentication, Module: "auth", Action: "login", Outcome: audit.OutcomeFailure,
			ActorName: username, IP: ip, UserAgent: r.UserAgent(), TargetType: "user",
			TargetID: username, TargetName: username, Detail: map[string]any{"error": reason},
		}); err != nil {
			h.log.Error("audit login failure", "error", err, "username", username, "reason", reason)
		}
		message := "用户名或密码错误"
		h.rejectLogin(w, r, message)
	}
	if err != nil {
		if dberr.IsNotFound(err) {
			_ = security.VerifyPassword(dummyPasswordHash, password)
			failed("invalid credentials")
		} else {
			h.log.Error("login lookup", "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		}
		return
	}
	// Disabled accounts must not take a cheaper path than unknown users.
	if user.Status != "active" {
		_ = security.VerifyPassword(dummyPasswordHash, password)
		failed("invalid credentials")
		return
	}
	now := time.Now().Unix()
	locked := user.LockedUntil < 0 || user.LockedUntil > now
	if user.LockedUntil > 0 && user.LockedUntil <= now {
		// 锁定期已过：先清零，让这次登录重新拥有完整的尝试次数。
		if err := h.q.ClearLoginFailures(r.Context(), store.ClearLoginFailuresParams{
			UpdatedAt: now, ID: user.ID,
		}); err != nil {
			h.log.Error("clear expired login lock", "error", err, "user_id", user.ID)
		} else {
			user.FailedLoginAttempts = 0
			user.LockedUntil = 0
			locked = false
		}
	}
	if locked {
		_ = security.VerifyPassword(dummyPasswordHash, password)
		if err := h.rec.Record(r.Context(), audit.Event{
			EventType: audit.EventAuthentication, Module: "auth", Action: "login", Outcome: audit.OutcomeFailure,
			ActorID: user.ID, ActorName: user.Username, IP: ip, UserAgent: r.UserAgent(),
			TargetType: "user", TargetID: strconv.FormatInt(user.ID, 10), TargetName: user.Username,
			Detail: map[string]any{"error": "account locked"},
		}); err != nil {
			h.log.Error("audit locked login", "error", err, "user_id", user.ID)
		}
		h.rejectLogin(w, r, "账号已锁定，请稍后重试或联系管理员")
		return
	}
	if !security.VerifyPassword(user.PasswordHash, password) {
		h.registerLoginFailure(r, user, now)
		failed("invalid credentials")
		return
	}

	// 初始密码是随机临时密码，账号被标记为必须改密；首次登录后只能进入
	// 个人中心，完成改密前无法使用其他功能。
	// 成功登录清零失败计数；写失败只记日志，不能把已通过的密码校验挡回去。
	if user.FailedLoginAttempts > 0 || user.LockedUntil != 0 {
		if err := h.q.ClearLoginFailures(r.Context(), store.ClearLoginFailuresParams{
			UpdatedAt: now, ID: user.ID,
		}); err != nil {
			h.log.Error("clear login failures", "error", err, "user_id", user.ID)
		}
	}

	// 口令有效期：到期后旧密码不再允许长期使用，登录成功即标记为「必须先改密」。
	// 设置 days=0 表示不限制；password_changed_at=0 是迁移前的历史数据，按不判定处理。
	if days := h.st.PasswordValidDays(); days > 0 && user.PasswordChangedAt > 0 {
		expiredAt := user.PasswordChangedAt + int64(days)*86400
		if now > expiredAt {
			if err := h.q.SetUserMustChangePassword(r.Context(), store.SetUserMustChangePasswordParams{
				MustChangePassword: 1, UpdatedAt: now, ID: user.ID,
			}); err != nil {
				h.log.Error("mark expired password", "error", err, "user_id", user.ID)
				if auditErr := h.rec.Record(r.Context(), audit.Event{
					EventType: audit.EventSecurity, Module: "auth", Action: "password_expired", Outcome: audit.OutcomeFailure,
					ActorID: user.ID, ActorName: user.Username, IP: ip, UserAgent: r.UserAgent(),
					TargetType: "user", TargetID: strconv.FormatInt(user.ID, 10), TargetName: user.Username,
					Detail: map[string]any{"error": "mark must_change_password failed"},
				}); auditErr != nil {
					h.log.Error("audit expired password failure", "error", auditErr, "user_id", user.ID)
				}
				// 标记失败就不能发普通会话，否则用户会绕过强制改密。
				httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
				return
			}
			user.MustChangePassword = 1
			if err := h.rec.Record(r.Context(), audit.Event{
				EventType: audit.EventSecurity, Module: "auth", Action: "password_expired", Outcome: audit.OutcomeSuccess,
				ActorID: user.ID, ActorName: user.Username, IP: ip, UserAgent: r.UserAgent(),
				TargetType: "user", TargetID: strconv.FormatInt(user.ID, 10), TargetName: user.Username,
				Detail: map[string]any{
					"valid_days": days,
					"changed_at": user.PasswordChangedAt,
					"expired_at": expiredAt,
				},
			}); err != nil {
				h.log.Error("audit expired password", "error", err, "user_id", user.ID)
			}
		}
	}

	token, _, err := h.sm.Create(r.Context(), user.ID, ip, r.UserAgent())
	if err != nil {
		h.log.Error("login session", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	h.sm.SetCookie(w, token)
	// The anonymous login token is single-use; expire it once a session exists.
	http.SetCookie(w, &http.Cookie{
		Name: h.loginCookieName(), Value: "", Path: "/", HttpOnly: true,
		Secure: h.cfg.CookieSecure, SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
	if err := h.rec.Record(r.Context(), audit.Event{
		EventType: audit.EventAuthentication, Module: "auth", Action: "login", Outcome: audit.OutcomeSuccess,
		ActorID: user.ID, ActorName: user.Username, IP: ip, UserAgent: r.UserAgent(),
		TargetType: "user", TargetID: strconv.FormatInt(user.ID, 10), TargetName: user.Username,
	}); err != nil {
		// 同上：只记日志，不让审计库故障把已成功的登录挡回去。
		h.log.Error("audit login success", "error", err, "user_id", user.ID)
	}
	target := "/account"
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// rejectLogin 按登录表单的渲染方式返回错误：HTMX 请求回字段错误片段，
// 普通请求回纯文本。统一 422，避免 HTMX 的 4xx 策略把错误吞掉。
func (h *Handler) rejectLogin(w http.ResponseWriter, r *http.Request, message string) {
	if httpx.IsHTMX(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = components.Errors(message).Render(r.Context(), w)
		return
	}
	httpx.Error(w, r, http.StatusUnprocessableEntity, message)
}

// registerLoginFailure 原子地累加失败次数，达到阈值时写入锁定截止时间。
// 阈值 0 表示关闭；时长 0 表示永久锁定（-1），由管理员解锁或重置密码解除。
func (h *Handler) registerLoginFailure(r *http.Request, user store.User, now int64) {
	threshold := h.st.LoginLockThreshold()
	if threshold <= 0 {
		return
	}
	lockUntil := int64(-1)
	if minutes := h.st.LoginLockMinutes(); minutes > 0 {
		lockUntil = time.Now().Add(time.Duration(minutes) * time.Minute).Unix()
	}
	result, err := h.q.RecordLoginFailure(r.Context(), store.RecordLoginFailureParams{
		Threshold: int64(threshold), LockUntil: lockUntil, Now: now, ID: user.ID,
	})
	if err != nil {
		h.log.Error("record login failure", "error", err, "user_id", user.ID)
		return
	}
	if result.LockedUntil == 0 {
		return
	}
	// 只在本轮锁定真正生效时写一条安全事件，之后的每次尝试不再重复刷屏。
	if err := h.rec.Record(r.Context(), audit.Event{
		EventType: audit.EventSecurity, Module: "auth", Action: "lock", Outcome: audit.OutcomeSuccess,
		ActorID: user.ID, ActorName: user.Username, IP: ctxutil.ClientIP(r.Context()),
		UserAgent: r.UserAgent(), TargetType: "user", TargetID: strconv.FormatInt(user.ID, 10), TargetName: user.Username,
		Detail: map[string]any{
			"failed_attempts": result.FailedLoginAttempts,
			"locked_until":    result.LockedUntil,
		},
	}); err != nil {
		h.log.Error("audit account lock", "error", err, "user_id", user.ID)
	}
}

// logout 先撤销会话、再在同一个事务里写成功审计。
//
// 顺序不能反：先记成功再撤销，一旦撤销失败，库里就留下一条“已退出”的
// 记录，而 Cookie 仍能继续使用 —— 审计说谎，风险却还在。撤销失败时
// 只记一条 failure，并保留 Cookie 让用户重试。
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	token := h.sm.CookieToken(r)
	ip := ctxutil.ClientIP(r.Context())

	if s.Authenticated() {
		if err := h.revokeAndAudit(r.Context(), r, s, token, ip); err != nil {
			h.log.Error("logout revoke", "error", err)
			_ = h.rec.Record(r.Context(), audit.Event{
				EventType: audit.EventAuthentication, Module: "auth", Action: "logout", Outcome: audit.OutcomeFailure,
				ActorID: s.UserID, ActorName: s.Username, IP: ip,
				UserAgent: r.UserAgent(), TargetType: "user", TargetID: strconv.FormatInt(s.UserID, 10), TargetName: s.Username,
				Detail: map[string]any{"error": "revoke failed"},
			})
			httpx.Error(w, r, http.StatusServiceUnavailable, "退出失败，请稍后重试")
			return
		}
	} else if err := h.sm.Revoke(r.Context(), token); err != nil {
		// 未登录状态下没有可写的审计主体，撤销失败只记日志。
		h.log.Error("logout revoke anonymous", "error", err)
	}

	h.sm.ClearCookie(w)
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// revokeAndAudit 把会话撤销与成功审计放进同一个事务：要么两者都生效，
// 要么都不生效，避免出现“审计说退出成功、会话其实还在”的中间态。
func (h *Handler) revokeAndAudit(ctx context.Context, r *http.Request, s session.SessionInfo, token, ip string) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin logout: %w", err)
	}
	defer tx.Rollback()
	qt := h.q.WithTx(tx)
	if token != "" {
		if err := h.sm.WithQuerier(qt).Revoke(ctx, token); err != nil {
			return err
		}
	}
	if err := audit.New(qt, h.log).Record(ctx, audit.Event{
		EventType: audit.EventAuthentication, Module: "auth", Action: "logout", Outcome: audit.OutcomeSuccess,
		ActorID: s.UserID, ActorName: s.Username, IP: ip,
		UserAgent: r.UserAgent(), TargetType: "user", TargetID: strconv.FormatInt(s.UserID, 10), TargetName: s.Username,
	}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit logout: %w", err)
	}
	return nil
}
