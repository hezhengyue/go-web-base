package tests

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/platform/session"
	"github.com/your-org/go-web-base/internal/store"
)

func TestSessionCreateResolveAndStorage(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")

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
	secure := session.New(q, db, cfg.SessionTTL, true, "")
	if secure.CookieName() != "__Host-goweb_session" {
		t.Fatalf("unexpected secure cookie name: %s", secure.CookieName())
	}
}

// 总时限为 0（永不过期）的会话也必须按空闲时间回收，否则行会永久堆积。
func TestDeleteStaleSessionsReclaimsIdleUnbounded(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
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
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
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

// 并发请求各自算时间戳后写库，较早的时间戳可能最后到达。TouchSession 必须
// 只前进不后退，否则 last_seen_at 会倒退，用户被提前判空闲。
func TestTouchSessionNeverMovesLastSeenBackwards(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "touch-order")
	if err != nil {
		t.Fatal(err)
	}
	hash := security.SHA256Hex(token)
	newer := time.Now().Unix()
	older := newer - 100
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, newer, hash)
	if err := q.TouchSession(ctx, store.TouchSessionParams{LastSeenAt: older, TokenHash: hash}); err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := db.QueryRowContext(ctx,
		`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, hash).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != newer {
		t.Fatalf("last_seen_at moved backwards: got %d, want %d", got, newer)
	}
}

// 续期失败必须作为后端错误返回，不能吞掉，也不能伪装成会话失效；
// 会话行应当保留，下一次数据库恢复后用户仍可用原 Cookie。
func TestSessionTouchFailureReturnsBackendError(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "touch-failure")
	if err != nil {
		t.Fatal(err)
	}
	hash := security.SHA256Hex(token)
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		time.Now().Add(-2*time.Minute).Unix(), hash)
	installFailSessionTouchTrigger(t, db)

	_, err = sm.GetSession(ctx, token)
	if err == nil {
		t.Fatal("session lookup ignored a failed activity refresh")
	}
	if errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("touch failure was misclassified as missing session: %v", err)
	}
	if !strings.Contains(err.Error(), "refresh session activity") {
		t.Fatalf("unexpected error: %v", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, hash).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("session row removed after touch failure: %d", count)
	}
}

// 后台清理和请求路径必须用同一个误差窗口，否则每小时一次的清理会按精确
// idle 删掉数据库时间还没续期的活跃会话。1 分钟配置对应 90 秒截止点。
func TestIdleCutoffIncludesTouchLag(t *testing.T) {
	now := time.Unix(1000, 0)
	if got, want := session.IdleCutoff(now, time.Minute), now.Add(-90*time.Second).Unix(); got != want {
		t.Fatalf("IdleCutoff(1m) = %d, want %d", got, want)
	}
	if got := session.IdleCutoff(now, 0); got != 0 {
		t.Fatalf("IdleCutoff(disabled) = %d, want 0", got)
	}
}

// 后台清理必须和请求路径使用同一个误差窗口：1 分钟配置下，库里 65 秒前
// 的活跃会话不能被清理，真正超过 90 秒的才删。
func TestDeleteStaleSessionsHonoursIdleGrace(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	activeToken, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "active")
	if err != nil {
		t.Fatal(err)
	}
	staleToken, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "stale")
	if err != nil {
		t.Fatal(err)
	}
	nowTime := time.Now()
	now := nowTime.Unix()
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, last_seen_at = ? WHERE token_hash = ?`,
		now-65, security.SHA256Hex(activeToken))
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, last_seen_at = ? WHERE token_hash = ?`,
		now-100, security.SHA256Hex(staleToken))
	if err := q.DeleteStaleSessions(ctx, store.DeleteStaleSessionsParams{
		Now: now, IdleCutoff: session.IdleCutoff(nowTime, time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	var activeCount, staleCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`,
		security.SHA256Hex(activeToken)).Scan(&activeCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`,
		security.SHA256Hex(staleToken)).Scan(&staleCount); err != nil {
		t.Fatal(err)
	}
	if activeCount != 1 || staleCount != 0 {
		t.Fatalf("idle grace purge: active=%d stale=%d, want 1/0", activeCount, staleCount)
	}
}

func TestSessionNotFoundAndExpiry(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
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
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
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

// 两个会话超时都关闭时（expires_at=0、idle_cutoff=0），后台清理仍必须靠
// 最长寿命兜底回收旧行，否则 sessions 表会无限堆积。
func TestDeleteStaleSessionsReclaimsWhenTimeoutsDisabled(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	oldToken, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "old")
	if err != nil {
		t.Fatal(err)
	}
	freshToken, _, err := sm.Create(ctx, user.ID, "127.0.0.1", "fresh")
	if err != nil {
		t.Fatal(err)
	}
	nowTime := time.Now()
	now := nowTime.Unix()
	old := now - int64(session.MaxLifetime/time.Second) - 3600
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, created_at = ?, last_seen_at = ? WHERE token_hash = ?`,
		old, now, security.SHA256Hex(oldToken))
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, last_seen_at = ? WHERE token_hash = ?`,
		now, security.SHA256Hex(freshToken))
	if err := q.DeleteStaleSessions(ctx, store.DeleteStaleSessionsParams{
		Now: now, IdleCutoff: 0, MaxAgeCutoff: session.MaxAgeCutoff(nowTime),
	}); err != nil {
		t.Fatal(err)
	}
	var oldCount, freshCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, security.SHA256Hex(oldToken)).Scan(&oldCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, security.SHA256Hex(freshToken)).Scan(&freshCount); err != nil {
		t.Fatal(err)
	}
	if oldCount != 0 || freshCount != 1 {
		t.Fatalf("max-age purge: old=%d fresh=%d, want 0/1", oldCount, freshCount)
	}
}

// 请求路径与后台清理必须给出同样的结论：超龄会话即使一直续期也会被注销。
func TestGetSessionRejectsBeyondMaxLifetime(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, "")
	user, err := q.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sm.Create(ctx, user.ID, "", "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	old := now - int64(session.MaxLifetime/time.Second) - 3600
	mustExec(t, db, `UPDATE sessions SET expires_at = 0, created_at = ?, last_seen_at = ? WHERE token_hash = ?`,
		old, now, security.SHA256Hex(token))
	if _, err := sm.GetSession(ctx, token); !errors.Is(err, session.ErrSessionNotFound) {
		t.Fatalf("over-age session: %v, want ErrSessionNotFound", err)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sessions WHERE token_hash = ?`, security.SHA256Hex(token)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("over-age session row count=%d, want 0", count)
	}
}
