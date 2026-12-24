package tests

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

func TestLoginIPWhitelist(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `INSERT INTO app_settings (key, value, updated_at) VALUES ('login_ip_whitelist', '10.0.0.0/8', ?)`, time.Now().Unix())

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// httptest 的默认来源 IP 是 192.0.2.1，不在 10.0.0.0/8 内。
	blocked := postLogin(t, h, "admin", testPassword, "go-test")
	if blocked.Code != http.StatusUnprocessableEntity || !strings.Contains(blocked.Body.String(), "不在登录白名单") {
		t.Fatalf("blocked login = %d %s", blocked.Code, blocked.Body.String())
	}
	var blockedAudits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action = 'login_blocked'`).Scan(&blockedAudits); err != nil {
		t.Fatal(err)
	}
	if blockedAudits != 1 {
		t.Fatalf("blocked login audit rows = %d, want 1", blockedAudits)
	}

	mustExec(t, db, `UPDATE app_settings SET value = '192.0.2.0/24' WHERE key = 'login_ip_whitelist'`)
	h, err = buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	if rec := postLogin(t, h, "admin", testPassword, "go-test"); rec.Code != http.StatusSeeOther {
		t.Fatalf("allowed login = %d %s", rec.Code, rec.Body.String())
	}
}

func TestGeneratedAdminPasswordAllowedFromRemote(t *testing.T) {
	db, cfg := newDB(t)
	password, err := security.GenerateTemporaryPassword()
	if err != nil {
		t.Fatal(err)
	}
	hash, err := security.HashPasswordRaw(password)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET password_hash = ?, must_change_password = 1 WHERE username = 'admin'`, hash)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// httptest 的默认来源 IP 是 192.0.2.1，这里验证随机初始密码不再受来源限制。
	rec := postLogin(t, h, "admin", password, "go-test")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("generated admin login = %d %s", rec.Code, rec.Body.String())
	}
}

// 白名单保存时不能把当前操作者自己排除在外，否则一次误操作就会全员锁死。
func TestWhitelistRejectsSelfLockout(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"login_ip_whitelist": {"10.0.0.0/8"}}
	rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "把自己锁在外面") {
		t.Fatalf("self-lockout save = %d %s", rec.Code, rec.Body.String())
	}
	var value string
	if err := db.QueryRow(`SELECT COALESCE((SELECT value FROM app_settings WHERE key = 'login_ip_whitelist'), '')`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "" {
		t.Fatalf("rejected whitelist was persisted: %q", value)
	}
}

func TestLoginLockoutUnlockAndReset(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	mustExec(t, db, `INSERT INTO app_settings (key, value, updated_at) VALUES ('login_lock_threshold', '3', ?)`, time.Now().Unix())
	mustExec(t, db, `INSERT INTO app_settings (key, value, updated_at) VALUES ('login_lock_minutes', '15', ?)`, time.Now().Unix())

	if _, err := users.CreateUserTx(ctx, db, q, slog.New(slog.NewTextHandler(io.Discard, nil)), users.CreateUserInput{
		Username: "lockme", DisplayName: "锁定测试", Password: testPassword, Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if rec := postLogin(t, h, "lockme", "Wrong-Password-000", "go-test"); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("wrong password #%d = %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	var attempts, lockedUntil int64
	if err := db.QueryRow(`SELECT failed_login_attempts, locked_until FROM users WHERE username = 'lockme'`).
		Scan(&attempts, &lockedUntil); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || lockedUntil <= time.Now().Unix() {
		t.Fatalf("after threshold: attempts=%d locked_until=%d", attempts, lockedUntil)
	}
	if rec := postLogin(t, h, "lockme", testPassword, "go-test"); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "账号已锁定") {
		t.Fatalf("locked login = %d %s", rec.Code, rec.Body.String())
	}

	// 管理员在用户列表点「解锁」后，正确密码立即可登录。
	var userID int64
	if err := db.QueryRow(`SELECT id FROM users WHERE username = 'lockme'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	adminCookie, adminCSRF := makeSession(t, db, cfg, "admin")
	unlock := request(h, http.MethodPost, fmt.Sprintf("/admin/users/%d/unlock", userID),
		strings.NewReader(""), adminCookie, adminCSRF, false)
	if unlock.Code != http.StatusSeeOther {
		t.Fatalf("unlock = %d %s", unlock.Code, unlock.Body.String())
	}
	if err := db.QueryRow(`SELECT locked_until FROM users WHERE id = ?`, userID).Scan(&lockedUntil); err != nil {
		t.Fatal(err)
	}
	if lockedUntil != 0 {
		t.Fatalf("locked_until after unlock = %d", lockedUntil)
	}
	if rec := postLogin(t, h, "lockme", testPassword, "go-test"); rec.Code != http.StatusSeeOther {
		t.Fatalf("login after unlock = %d %s", rec.Code, rec.Body.String())
	}

	// 再锁一次，验证「重置密码」同样能解除锁定。
	for i := 0; i < 3; i++ {
		postLogin(t, h, "lockme", "Wrong-Password-000", "go-test")
	}
	if err := users.ResetPasswordTx(ctx, db, q, slog.New(slog.NewTextHandler(io.Discard, nil)),
		userID, "New-Strong-Password-456", false, adminActor()); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT failed_login_attempts, locked_until FROM users WHERE id = ?`, userID).
		Scan(&attempts, &lockedUntil); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 || lockedUntil != 0 {
		t.Fatalf("reset did not clear lock: attempts=%d locked_until=%d", attempts, lockedUntil)
	}
	if rec := postLogin(t, h, "lockme", "New-Strong-Password-456", "go-test"); rec.Code != http.StatusSeeOther {
		t.Fatalf("login after reset = %d %s", rec.Code, rec.Body.String())
	}
}

func TestPasswordPolicy(t *testing.T) {
	weak := []string{
		"short-1A",
		"alllowercaseletters",
		"ALLUPPERCASELETTERS",
		"1234567890123",
		"Has Space In Password1",
	}
	for _, password := range weak {
		if err := security.ValidatePasswordStrength(password); err == nil {
			t.Fatalf("weak password accepted: %q", password)
		}
	}
	if err := security.ValidatePasswordStrength("Good-Password-123"); err != nil {
		t.Fatalf("strong password rejected: %v", err)
	}
	if err := security.ValidatePasswordForUser("Admin-Account-123", "admin-account-123"); err == nil {
		t.Fatal("password equal to username accepted")
	}
}

func TestIPWhitelistParsing(t *testing.T) {
	ok, err := security.IPAllowed("192.168.10.7", "10.0.0.0/8\n192.168.10.0/24")
	if err != nil || !ok {
		t.Fatalf("CIDR match = %v, %v", ok, err)
	}
	ok, err = security.IPAllowed("10.1.2.3", "10.0.0.0/8")
	if err != nil || !ok {
		t.Fatalf("single rule match = %v, %v", ok, err)
	}
	ok, err = security.IPAllowed("172.16.0.1", "10.0.0.0/8,192.168.10.0/24")
	if err != nil || ok {
		t.Fatalf("outside match = %v, %v", ok, err)
	}
	if _, err := security.ParseIPWhitelist("not-an-ip"); err == nil {
		t.Fatal("invalid whitelist entry accepted")
	}
}
