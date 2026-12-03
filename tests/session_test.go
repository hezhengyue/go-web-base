package tests

import (
	"context"
	"errors"
	"testing"
	"time"

	"goweb/internal/platform/security"
	"goweb/internal/platform/session"
	"goweb/internal/store"
)

func TestSessionCreateResolveAndStorage(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure, "")

	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, csrf, err := sm.Create(ctx, user.ID, "127.0.0.1", "test-agent")
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if token == "" || csrf == "" || token == csrf {
		t.Fatal("invalid token/csrf pair")
	}
	// Only the digest is persisted.
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT token_hash FROM sessions WHERE user_id = ?`, user.ID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != security.SHA256Hex(token) || stored == token {
		t.Fatal("session token was stored in the clear")
	}

	info, err := sm.GetSession(ctx, token)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	if info.UserID != user.ID || info.Username != "admin" || info.CSRF != csrf {
		t.Fatalf("unexpected session info: %+v", info)
	}
	if !info.Authenticated() || !info.HasRole("admin") || !info.HasPermission("users:write") {
		t.Fatalf("roles/permissions not hydrated: %+v", info)
	}
	if !info.MustChangePassword {
		t.Fatal("bootstrapped admin must be forced to change password")
	}
	if sm.CookieName() != "goweb_session" {
		t.Fatalf("unexpected dev cookie name: %s", sm.CookieName())
	}
	secure := session.New(q, cfg.SessionTTL, true, "")
	if secure.CookieName() != "__Host-goweb_session" {
		t.Fatalf("unexpected secure cookie name: %s", secure.CookieName())
	}
}

func TestSessionNotFoundAndExpiry(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sm.GetSession(ctx, ""); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("empty token: %v", err)
	}
	mustExec(t, db, `UPDATE sessions SET expires_at = ? WHERE user_id = ?`, time.Now().Unix()-1, user.ID)
	if _, err := sm.GetSession(ctx, token); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("expired session: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, user.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expired session was not cleaned up: %d", count)
	}
}

func TestSessionRevokeAndBackendError(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := sm.Revoke(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.GetSession(ctx, token); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("revoked session: %v", err)
	}

	// A closed database must be a backend error, not "session not found".
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.GetSession(ctx, token); err == nil || errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("backend failure misclassified: %v", err)
	}
}
