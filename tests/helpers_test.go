package tests

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"goweb/internal/app"
	"goweb/internal/config"
	"goweb/internal/platform/database"
)

const testPassword = "a-very-strong-password-123"

// testEnv returns a valid environment map with a per-test temporary database.
func testEnv(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	return map[string]string{
		"APP_ENV":                "dev",
		"DB_PATH":                filepath.Join(dir, "goweb.db"),
		"ADMIN_INIT_PASSWORD":    testPassword,
		"COOKIE_SECURE":          "false",
		"RATE_LIMIT_RPS":         "200",
		"RATE_LIMIT_BURST":       "400",
		"LOGIN_RATE_LIMIT_RPS":   "200",
		"LOGIN_RATE_LIMIT_BURST": "400",
		"MAX_BODY_BYTES":         "1048576",
		"TRUSTED_PROXY_CIDRS":    "127.0.0.1/32,::1/128",
	}
}

func loadTestConfig(t *testing.T) config.Config {
	t.Helper()
	env := testEnv(t)
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("load test config: %v", err)
	}
	return cfg
}

// newDB opens, migrates and seeds a fresh database for one test.
func newDB(t *testing.T) (*sql.DB, config.Config) {
	t.Helper()
	cfg := loadTestConfig(t)
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := database.Seed(context.Background(), db, cfg.AdminInitPassword, nil); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return db, cfg
}

// buildHandler produces the exact production router with a quiet logger.
func buildHandler(cfg config.Config, db *sql.DB) (http.Handler, error) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return app.NewHandler(cfg, db, log)
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}
