package tests

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/app"
	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/database"
	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
	"github.com/your-org/go-web-base/internal/web/middleware"
)

// P0 #1: each key owns its own bucket; a flooded key must not deny a quiet one.
func TestLimiterPerKeyIsolation(t *testing.T) {
	// rps=1, burst=2, global ceiling is 64x so it will not trip here.
	l := middleware.NewBoundedLimiter(1, 2, 16)
	if !l.Allow("flood") || !l.Allow("flood") {
		t.Fatal("first two tokens for flood should be allowed")
	}
	if l.Allow("flood") {
		t.Fatal("flood bucket should be exhausted")
	}
	// A different key still has its full allowance.
	if !l.Allow("quiet") || !l.Allow("quiet") {
		t.Fatal("quiet key was starved by the flooded key")
	}
}

// P0 #2: the access log must contain the middleware-generated request id and
// the resolved client IP, not the raw header.
func TestRequestIDAndClientIPInAccessLog(t *testing.T) {
	db, cfg := newDB(t)
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	h, err := app.NewHandler(cfg, db, log)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Request-ID", "spoofed-id") // trusted proxy, valid shape -> accepted
	req.Header.Set("X-Forwarded-For", "203.0.113.77")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	line := buf.String()
	if !strings.Contains(line, "request_id=spoofed-id") {
		t.Fatalf("request id missing from access log: %s", line)
	}
	if !strings.Contains(line, "client_ip=203.0.113.77") {
		t.Fatalf("client ip missing from access log: %s", line)
	}
}

// P0 #2b: an untrusted caller's header is ignored in the log as well.
func TestRequestIDGeneratedIsLogged(t *testing.T) {
	db, cfg := newDB(t)
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	h, err := app.NewHandler(cfg, db, log)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.Header.Set("X-Request-ID", "attacker-id")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	line := buf.String()
	generated := rec.Header().Get("X-Request-ID")
	if generated == "" || generated == "attacker-id" {
		t.Fatalf("bad generated id %q", generated)
	}
	if !strings.Contains(line, "request_id="+generated) {
		t.Fatalf("generated id not in access log: %s", line)
	}
	if strings.Contains(line, "attacker-id") {
		t.Fatalf("spoofed id leaked into access log: %s", line)
	}
}

// P0 #3: creating a user writes exactly one audit row, inside the transaction.
func TestCreateUserSingleAudit(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "audit-once", DisplayName: "Audit Once", Password: testPassword,
		RoleID: roleIDByName(t, q, testOperatorCode), Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT COUNT(*) FROM audit_logs WHERE module='users' AND action='create' AND target_id=?`,
		strconv.FormatInt(id, 10))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var n int
	if rows.Next() {
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatalf("create audit rows = %d, want 1", n)
	}
	_ = cfg
}

// P0 #4: the last active admin cannot be disabled or demoted.
func TestLastAdminProtected(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	admin, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}

	// Only one admin exists: disabling must fail.
	if err := users.SetStatusTx(ctx, db, q, nil, admin.ID, "disabled", adminActor()); err == nil {
		t.Fatal("disabling the last admin unexpectedly succeeded")
	}
	// Demoting the admin (switching it to a non-admin role) must fail too.
	if err := users.SetRoleTx(ctx, db, q, nil, admin.ID, roleIDByName(t, q, testOperatorCode), adminActor()); err == nil {
		t.Fatal("demoting the last admin unexpectedly succeeded")
	}

	// With a second admin, both operations succeed.
	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "admin2", DisplayName: "Admin Two", Password: testPassword,
		RoleID: roleIDByName(t, q, rbac.SystemAdminCode), Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := users.SetRoleTx(ctx, db, q, nil, admin.ID, roleIDByName(t, q, testOperatorCode), adminActor()); err != nil {
		t.Fatalf("demote with a second admin should succeed: %v", err)
	}
}

// P0 #5: Seed must not reset an administrator's permission edits on restart.
func TestSeedDoesNotResetPermissions(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	adminRole, err := q.GetRoleByCode(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	// Admin removes one default permission.
	mustExec(t, db, `DELETE FROM role_permissions WHERE role_id=? AND permission='audit:read'`, adminRole.ID)
	// Admin adds a custom permission.
	mustExec(t, db, `INSERT INTO role_permissions (role_id, permission) VALUES (?, 'custom:perm')`, adminRole.ID)

	if err := database.Seed(ctx, db, testPassword, nil); err != nil {
		t.Fatal(err)
	}
	var removedStillGone int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_permissions WHERE role_id=? AND permission='audit:read'`, adminRole.ID).Scan(&removedStillGone); err != nil {
		t.Fatal(err)
	}
	if removedStillGone != 0 {
		t.Fatal("seed re-added a permission the admin removed")
	}
	var custom int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM role_permissions WHERE role_id=? AND permission='custom:perm'`, adminRole.ID).Scan(&custom); err != nil {
		t.Fatal(err)
	}
	if custom != 1 {
		t.Fatal("seed deleted an admin-added permission")
	}
}

// P1: WAL is actually enabled on the live connection, matching the docs.
func TestWALPragmaEnabled(t *testing.T) {
	db, _ := newDB(t)
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
}

// P1: an already-existing data directory is tightened to 0700 on open.
func TestDataDirectoryPermissionsTightened(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode bits are not meaningful on Windows")
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "data")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	env := testEnv(t)
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetAppDir(filepath.Dir(sub))
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	info, err := os.Stat(sub)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0700 {
		t.Fatalf("data dir mode = %o, want 700", got)
	}
}

// P1: user input is validated in the Service, independent of HTML forms.
func TestServiceInputValidation(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	bad := []users.CreateUserInput{
		{Username: "a", DisplayName: "OK", Password: testPassword, Actor: adminActor()},
		{Username: "has space", DisplayName: "OK", Password: testPassword, Actor: adminActor()},
		{Username: "bad/name", DisplayName: "OK", Password: testPassword, Actor: adminActor()},
		{Username: "ａdmin", DisplayName: "OK", Password: testPassword, Actor: adminActor()},
		{Username: "validname", DisplayName: "", Password: testPassword, Actor: adminActor()},
	}
	for _, in := range bad {
		if _, err := users.CreateUserTx(ctx, db, q, nil, in); err == nil {
			t.Fatalf("invalid input accepted: %+v", in)
		}
	}
	// 建号时指定的角色会被实际写入，且只有一个。
	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "dedupe", DisplayName: "Dedupe", Password: testPassword,
		RoleID: roleIDByName(t, q, testOperatorCode), Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := roleNameOf(t, q, id); got != "业务管理员" {
		t.Fatalf("roles after create = %q, want 业务管理员", got)
	}
}
