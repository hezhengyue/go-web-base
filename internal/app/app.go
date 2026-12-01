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
	"goweb/internal/platform/session"
	"goweb/internal/store"
	"goweb/internal/users"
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
		http.Error(w, "forbidden: cross-origin request", http.StatusForbidden)
	}))

	authH := auth.New(db, q, sm, rec, loginLimiter, cfg, log)
	dashboardH := dashboard.New(log)
	usersH := users.New(db, q, sm, rec, cfg, log)
	auditH := auditview.New(q, log)
	// ServeMux instances are immutable once built; reuse them instead of
	// constructing a fresh one for every route prefix.
	authRoutes := authH.Routes()
	usersRoutes := usersH.Routes()

	business := http.NewServeMux()
	authOnly := func(h http.Handler) http.Handler { return middleware.Require(sm, rec, "")(h) }
	need := func(p string, h http.Handler) http.Handler { return middleware.Require(sm, rec, p)(h) }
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
	business.Handle("GET /dashboard", need("dashboard:read", dashboardH.Routes()))
	business.Handle("GET /users", need("users:read", usersRoutes))
	business.Handle("POST /users", need("users:write", usersRoutes))
	// Every /users/ route is registered explicitly with its own permission.
	// There is deliberately no GET or POST /users/ catch-all: a route added
	// to users.Routes() later stays 404 until it is granted here (default
	// deny), instead of inheriting a broad permission or a stray 405.
	business.Handle("GET /users/new", need("users:write", usersRoutes))
	business.Handle("GET /users/{id}/roles", need("users:write", usersRoutes))
	business.Handle("GET /users/{id}/reset-password", need("users:write", usersRoutes))
	business.Handle("POST /users/{id}/status", need("users:write", usersRoutes))
	business.Handle("POST /users/{id}/roles", need("users:write", usersRoutes))
	business.Handle("POST /users/{id}/reset-password", need("users:write", usersRoutes))
	business.Handle("GET /roles", need("roles:read", usersRoutes))
	business.Handle("GET /change-password", authOnly(usersRoutes))
	business.Handle("POST /change-password", authOnly(usersRoutes))
	business.Handle("GET /audit", need("audit:read", auditH.Routes()))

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
