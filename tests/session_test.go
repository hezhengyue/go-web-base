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

// 总时限为 0（永不过期）的会话也必须按空闲时间回收，否则行会永久堆积。
func TestDeleteStaleSessionsReclaimsIdleUnbounded(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	oldToken, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "old")
	if err != nil {
		t.Fatal(err)
	}
	newToken, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "new")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, last_seen_at = ? WHERE token_hash = ?`,
		now-7200, security.SHA256Hex(oldToken))
	if err := q.DeleteStaleSessions(ctx, store.DeleteStaleSessionsParams{
		Now: now, IdleCutoff: now - 3600,
	}); err != nil {
		t.Fatal(err)
	}
	var oldCount, newCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, security.SHA256Hex(oldToken)).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, security.SHA256Hex(newToken)).Scan(&newCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 0 || newCount != 1 {
		t.Fatalf("stale purge: old=%d new=%d, want 0/1", oldCount, newCount)
	}
}

// 历史会话可能 last_seen_at=0（旧版本没有回写），空闲判断必须回退到
// created_at，否则这些行永远不会被清理。
func TestDeleteStaleSessionsFallsBackToCreatedAt(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "legacy")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, last_seen_at = 0, created_at = ? WHERE token_hash = ?`,
		now-7200, security.SHA256Hex(token))
	if err := q.DeleteStaleSessions(ctx, store.DeleteStaleSessionsParams{
		Now: now, IdleCutoff: now - 3600,
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, security.SHA256Hex(token)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("legacy session count = %d, want 0", count)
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
