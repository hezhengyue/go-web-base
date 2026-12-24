package tests

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/your-org/go-web-base/internal/app"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/platform/security"
)

// A fresh database must receive a random, policy-compliant bootstrap password.
// The password is exposed only through Runtime.InitialAdminPassword() and is
// never a fixed factory credential.
func TestBootstrapGeneratesRandomAdminPassword(t *testing.T) {
	cfg := loadTestConfig(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	rt, err := app.Open(cfg, log, true)
	if err != nil {
		t.Fatalf("open fresh app: %v", err)
	}
	defer rt.Close()

	if !rt.Bootstrapped() {
		t.Fatal("fresh database was not reported as bootstrapped")
	}
	password := rt.InitialAdminPassword()
	if password == "" || password == "admin" {
		t.Fatal("bootstrap password is empty or the old fixed password")
	}
	if err := security.ValidatePasswordStrength(password); err != nil {
		t.Fatalf("bootstrap password is not policy-compliant: %v", err)
	}

	var hash string
	if err := rt.DB().QueryRow(`SELECT password_hash FROM users WHERE username = 'admin'`).Scan(&hash); err != nil {
		t.Fatalf("read bootstrap hash: %v", err)
	}
	if !security.VerifyPassword(hash, password) {
		t.Fatal("stored hash does not match the generated bootstrap password")
	}
}

func TestSeedRejectsEmptyBootstrapPassword(t *testing.T) {
	cfg := loadTestConfig(t)
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := database.Seed(context.Background(), db, "", nil); err == nil {
		t.Fatal("database.Seed accepted an empty bootstrap password")
	}
}

// SeedWithResult must report false when another initialisation already created
// the administrator; this is what prevents a concurrent process from printing
// a password that was never stored.
func TestSeedWithResultReportsOnlyActualBootstrap(t *testing.T) {
	cfg := loadTestConfig(t)
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer db.Close()
	if err := database.Migrate(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	created, err := database.SeedWithResult(context.Background(), db, testPassword, nil)
	if err != nil {
		t.Fatalf("first seed: %v", err)
	}
	if !created {
		t.Fatal("first seed did not report administrator creation")
	}
	created, err = database.SeedWithResult(context.Background(), db, testPassword, nil)
	if err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if created {
		t.Fatal("second seed reported creating an administrator that already existed")
	}
}

// A failure while preparing TLS must happen before Seed creates an
// administrator; otherwise Open returns an error after the only copy of the
// random password has been lost.
func TestTLSFailureDoesNotBootstrapAdministrator(t *testing.T) {
	cfg := loadTestConfig(t)
	cfg.TLSMode = true
	blocker := filepath.Join(cfg.AppDir, "tls-blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	cfg.CertFile = filepath.Join(blocker, "server.crt")
	cfg.KeyFile = filepath.Join(blocker, "server.key")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := app.Open(cfg, log, true); err == nil {
		t.Fatal("app.Open accepted an impossible TLS certificate path")
	}
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatalf("reopen database: %v", err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		t.Fatalf("count users: %v", err)
	}
	if count != 0 {
		t.Fatalf("TLS failure left %d bootstrap user(s)", count)
	}
}
