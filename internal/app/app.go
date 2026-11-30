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
	"os"
	"os/signal"
	"syscall"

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
	if err := database.Migrate(db); err != nil {
		return err
	}
	if err := database.Seed(context.Background(), db, cfg.AdminInitPassword, log); err != nil {
		return err
	}
	handler, err := NewHandler(cfg, db, log)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: cfg.ConnTimeout,
		ReadTimeout:       cfg.ConnTimeout,
		WriteTimeout:      cfg.RequestTimeout + cfg.ConnTimeout,
		IdleTimeout:       cfg.RequestTimeout,
		BaseContext:       func(net.Listener) context.Context { return context.Background() },
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("server listening", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		log.Info("shutting down", "signal", sig.String())
	case err := <-errCh:
		return fmt.Errorf("listen and serve: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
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
	business.Handle("GET /login", authH.Routes())
	business.Handle("POST /login", authH.Routes())
	business.Handle("POST /logout", authOnly(authH.Routes()))
	business.Handle("GET /dashboard", need("dashboard:read", dashboardH.Routes()))
	business.Handle("GET /users", need("users:read", usersH.Routes()))
	business.Handle("POST /users", need("users:write", usersH.Routes()))
	business.Handle("GET /users/", need("users:read", usersH.Routes()))
	business.Handle("POST /users/", need("users:write", usersH.Routes()))
	business.Handle("GET /roles", need("roles:read", usersH.Routes()))
	business.Handle("GET /change-password", authOnly(usersH.Routes()))
	business.Handle("POST /change-password", authOnly(usersH.Routes()))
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
		middleware.SecurityHeaders(),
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
	root.Handle("/static/", static.Handler())
	root.Handle("/", chain)
	return root, nil
}
