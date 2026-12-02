// Package app assembles the router and manages the HTTP server lifecycle.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"goweb/internal/auditview"
	"goweb/internal/auth"
	"goweb/internal/config"
	"goweb/internal/dashboard"
	"goweb/internal/platform/audit"
	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/database"
	"goweb/internal/platform/rbac"
	"goweb/internal/platform/session"
	"goweb/internal/platform/settings"
	"goweb/internal/settingsview"
	"goweb/internal/store"
	"goweb/internal/users"
	"goweb/internal/web/layouts"
	"goweb/internal/web/middleware"
	"goweb/internal/web/static"
)

// Run initialises storage, builds the router and serves until a signal arrives
// or the listener fails. It returns only after graceful shutdown completes.
func Run(cfg config.Config, log *slog.Logger) error {
	db, err := database.Open(cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := database.Migrate(db); err != nil {
		return err
	}
	if err := database.Seed(ctx, db, cfg.AdminInitPassword, log); err != nil {
		return err
	}
	handler, err := NewHandler(cfg, db, log)
	if err != nil {
		return err
	}

	// Expired sessions are purged once at startup, then hourly. The deferred
	// barrier stops the goroutine and waits for it before db.Close() runs.
	cleanupDone := make(chan struct{})
	go func() {
		defer close(cleanupDone)
		purgeExpiredSessions(ctx, db, log)
	}()
	defer func() {
		stop()
		<-cleanupDone
	}()

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: cfg.ConnTimeout,
		ReadTimeout:       cfg.ConnTimeout,
		WriteTimeout:      cfg.RequestTimeout + cfg.ConnTimeout,
		// Keep-alive idle is unrelated to request execution time; 10s was too
		// aggressive for real browsers.
		IdleTimeout: 60 * time.Second,
		BaseContext: func(net.Listener) context.Context { return context.Background() },
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("server listening", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		log.Info("shutting down", "signal", "interrupt")
	case err := <-errCh:
		return fmt.Errorf("listen and serve: %w", err)
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}

// purgeExpiredSessions removes expired session rows until ctx is cancelled.
func purgeExpiredSessions(ctx context.Context, db *sql.DB, log *slog.Logger) {
	q := store.New(db)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := q.DeleteExpiredSessions(ctx, time.Now().Unix()); err != nil && ctx.Err() == nil {
			log.Error("purge expired sessions", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// NewHandler builds the full HTTP handler tree. It is exported so tests can
// exercise the exact production routing and middleware chain with httptest.
func NewHandler(cfg config.Config, db *sql.DB, log *slog.Logger) (http.Handler, error) {
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure)
	rec := audit.New(q, log)
	limiter := middleware.NewBoundedLimiter(cfg.RateLimitRPS, cfg.RateLimitBurst, 4096)
	loginLimiter := middleware.NewBoundedLimiter(cfg.LoginRateLimitRPS, cfg.LoginRateLimitBurst, 4096)

	cop := http.NewCrossOriginProtection()
	for _, origin := range cfg.TrustedOrigins {
		// Config already validated these; a second failure is a programming
		// error and must abort startup.
		if err := cop.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("trusted origin %q: %w", origin, err)
		}
	}
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "拒绝访问：跨站请求", http.StatusForbidden)
	}))

	settingsStore := settings.New(q)
	if err := settingsStore.Load(context.Background()); err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	// 站点名称由系统设置决定；缓存一份供布局渲染，保存后立即刷新。
	layouts.SetSiteName(settingsStore.Get("site_name"))

	authH := auth.New(db, q, sm, rec, loginLimiter, cfg, log)
	dashboardH := dashboard.New(db, q, cfg, log)
	usersH := users.New(db, q, sm, rec, cfg, log)
	auditH := auditview.New(q, log)
	settingsH := settingsview.New(db, q, settingsStore, log)
	// ServeMux instances are immutable once built; reuse them instead of
	// constructing a fresh one for every route prefix.
	authRoutes := authH.Routes()
	usersRoutes := usersH.Routes()
	settingsRoutes := settingsH.Routes()

	business := http.NewServeMux()
	authOnly := func(h http.Handler) http.Handler { return middleware.Require(sm, rec, "")(h) }
	need := func(p string, h http.Handler) http.Handler { return middleware.Require(sm, rec, p)(h) }
	adminOnly := func(h http.Handler) http.Handler { return middleware.RequireAdmin(sm, rec)(h) }
	business.Handle("GET /{$}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		target := "/dashboard"
		if !ctxutil.Session(r.Context()).Authenticated() {
			target = "/login"
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	}))
	business.Handle("GET /login", authRoutes)
	business.Handle("POST /login", authRoutes)
	business.Handle("POST /logout", authOnly(authRoutes))

	// 业务区：只要求已登录，不要求任何权限点。
	// 首页必须对所有已登录用户可用，否则无角色用户一登录就会撞上 403。
	business.Handle("GET /dashboard", authOnly(dashboardH.Routes()))

	// 个人中心：当前账号信息与自助改密，任何已登录用户可用。
	business.Handle("GET /account", authOnly(usersRoutes))
	business.Handle("POST /account/password", authOnly(usersRoutes))

	// 系统管理：统一收口到 /admin/*，与业务路由物理分层。
	// 每个路由显式声明权限点，不设 catch-all：新加的子路由默认 404，
	// 不会意外继承宽权限。
	//
	// 用户管理只有两个级别：users:read 看列表，users:write 管建号、改资料、
	// 启停、重置密码、分配角色。跨账号的越权保护不靠权限点，而由服务层的
	// guardTarget / assignableRole 统一裁决（不能动超级管理员、不能分配
	// 超出自己有效权限的角色、不能改自己的角色）。
	business.Handle("GET /admin/users", need(rbac.PermUsersRead, usersRoutes))
	business.Handle("GET /admin/users/new", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("POST /admin/users", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("GET /admin/users/{id}/edit", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("POST /admin/users/{id}/edit", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("POST /admin/users/{id}/status", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("GET /admin/users/{id}/password", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("GET /admin/users/{id}/password/dialog", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("POST /admin/users/{id}/password", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("GET /admin/users/{id}/roles", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("GET /admin/users/{id}/roles/dialog", need(rbac.PermUsersWrite, usersRoutes))
	business.Handle("POST /admin/users/{id}/roles", need(rbac.PermUsersWrite, usersRoutes))
	// 角色与权限定义属于系统安全配置：只允许超级管理员操作，不注册
	// roles:write 之类的权限点，普通管理员只能在用户管理里分配现有角色。
	business.Handle("GET /admin/roles", adminOnly(usersRoutes))
	business.Handle("GET /admin/roles/new", adminOnly(usersRoutes))
	business.Handle("POST /admin/roles", adminOnly(usersRoutes))
	business.Handle("GET /admin/roles/{id}", adminOnly(usersRoutes))
	business.Handle("POST /admin/roles/{id}", adminOnly(usersRoutes))
	business.Handle("POST /admin/roles/{id}/delete", adminOnly(usersRoutes))
	business.Handle("GET /admin/audit", need(rbac.PermAuditRead, auditH.Routes()))
	// 系统设置：读权限看表单，写权限才能保存。保存立即生效，无需重启。
	business.Handle("GET /admin/settings", need(rbac.PermSettingsRead, settingsRoutes))
	business.Handle("GET /admin/settings/dialog", need(rbac.PermSettingsWrite, settingsRoutes))
	business.Handle("POST /admin/settings", need(rbac.PermSettingsWrite, settingsRoutes))

	isTrusted := cfg.IsTrustedProxy
	// Order matters: resolve the client IP, then derive/validate the request
	// ID, and only THEN install the access logger so it can read both values
	// from the context. RequestLogger stays outside Recover so the recovery
	// middleware still sees the shared statusRecorder.
	chain := middleware.Chain(business,
		middleware.ClientIP(isTrusted),
		middleware.RequestID(log, isTrusted),
		middleware.RequestLogger(log),
		middleware.Recover(log),
		middleware.SecurityHeaders(cfg.CookieSecure),
		middleware.MaxBody(cfg.MaxBodyBytes),
		middleware.RequestTimeout(cfg.RequestTimeout),
		middleware.CrossOrigin(cop),
		middleware.RateLimit(limiter),
		middleware.SessionLoad(sm, log),
		middleware.CSRF(sm),
	)

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), cfg.ConnTimeout)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ready\n"))
	})
	// Health, readiness and static assets are mounted outside the business
	// middleware chain and therefore outside rate limiting.
	root.Handle("/static/", middleware.SecurityHeaders(cfg.CookieSecure)(static.Handler()))
	root.Handle("/", chain)
	return root, nil
}
