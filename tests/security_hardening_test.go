package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/security"
)

// postLogin performs the anonymous-token flow and then posts credentials with a
// chosen User-Agent, so tests can exercise request-derived audit fields.
func postLogin(t *testing.T, h http.Handler, username, password, userAgent string) *httptest.ResponseRecorder {
	t.Helper()
	get := httptest.NewRequest(http.MethodGet, "/login", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, get)
	match := csrfField.FindSubmatch(getRec.Body.Bytes())
	if len(match) != 2 {
		t.Fatalf("login form has no csrf field: %s", getRec.Body.String())
	}
	var loginCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if strings.Contains(c.Name, "login_csrf") {
			loginCookie = c
		}
	}
	if loginCookie == nil {
		t.Fatal("login page did not issue an anonymous csrf cookie")
	}
	form := url.Values{"username": {username}, "password": {password}, "_csrf": {string(match[1])}}
	post := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.Header.Set("User-Agent", userAgent)
	post.AddCookie(loginCookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, post)
	return rec
}

// 用户名格式不合法时必须在校验阶段就被拒绝：不查库、不写审计，也不占用
// 限流桶里针对某个真实账号的计数。
func TestLoginRejectsInvalidUsernameFormat(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, username string }{
		{"too short", "a"},
		{"too long", strings.Repeat("a", 65)},
		{"illegal char", "bad/name"},
		{"space inside", "bad name"},
	}
	for _, tc := range cases {
		rec := postLogin(t, h, tc.username, testPassword, "go-test")
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status = %d, want 422", tc.name, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "用户名") {
			t.Fatalf("%s: error message should mention 用户名, got %s", tc.name, rec.Body.String())
		}
	}
	var audited int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM audit_logs WHERE event_type = 'authentication'`).Scan(&audited); err != nil {
		t.Fatal(err)
	}
	if audited != 0 {
		t.Fatalf("rejected username format wrote %d audit rows, want 0", audited)
	}
}

// 超长 User-Agent 不能原样落库，否则单次请求就能写进 KB 级数据。
func TestAuditFieldsAreBounded(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	longUA := strings.Repeat("A", 4096)
	rec := postLogin(t, h, "nosuchuser", testPassword, longUA)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown user login = %d, want 422", rec.Code)
	}
	var uaLen, actorLen, targetLen int
	if err := db.QueryRowContext(context.Background(),
		`SELECT length(user_agent), length(actor_name), length(target_id)
		   FROM audit_logs ORDER BY id DESC LIMIT 1`).Scan(&uaLen, &actorLen, &targetLen); err != nil {
		t.Fatal(err)
	}
	if uaLen > 256 {
		t.Fatalf("user_agent stored %d runes, want <= 256", uaLen)
	}
	if actorLen > 128 || targetLen > 128 {
		t.Fatalf("actor_name=%d target_id=%d, want <= 128", actorLen, targetLen)
	}
}

// 退出登录：会话必须先撤销，成功审计才算数；两者在同一事务里提交。
func TestLogoutRevokesSessionBeforeSuccessAudit(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)

	rec := request(h, http.MethodPost, "/logout", nil, cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("logout = %d body=%s", rec.Code, rec.Body.String())
	}

	var sessions int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM sessions WHERE token_hash = ?`,
		security.SHA256Hex(cookie.Value)).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("session still present after logout: %d rows", sessions)
	}

	var successes, failures int
	if err := db.QueryRowContext(context.Background(),
		`SELECT
		    SUM(CASE WHEN outcome = 'success' THEN 1 ELSE 0 END),
		    SUM(CASE WHEN outcome = 'failure' THEN 1 ELSE 0 END)
		   FROM audit_logs WHERE action = 'logout'`).Scan(&successes, &failures); err != nil {
		t.Fatal(err)
	}
	if successes != 1 || failures != 0 {
		t.Fatalf("logout audit success=%d failure=%d, want 1/0", successes, failures)
	}
}

// 撤销失败时不能留下“退出成功”的审计行。
// 用一把已被外部删除的会话模拟撤销异常：先删行，再让 logout 走一遍。
// 这里验证的是失败路径不会误记成功——即便会话已不存在，也不该报成功。
func TestLogoutWithoutSessionDoesNotClaimSuccess(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)
	// 让 cookie 指向一个已经不存在的会话，模拟撤销前后端状态不一致。
	mustExec(t, db, `DELETE FROM sessions WHERE token_hash = ?`, security.SHA256Hex(cookie.Value))

	rec := request(h, http.MethodPost, "/logout", nil, cookie, csrf, false)
	// 会话已失效时请求会被 CSRF/登录守卫拦下（403 或 303 回登录页），
	// 关键是不能走到“记录成功”的分支。
	if rec.Code == http.StatusOK || rec.Code == http.StatusNoContent {
		t.Fatalf("logout without live session = %d, want a guard response", rec.Code)
	}
	var logged int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM audit_logs WHERE action = 'logout'`).Scan(&logged); err != nil {
		t.Fatal(err)
	}
	// 没有有效会话时中间件拿不到 SessionInfo，属于未登录退出：不写成功审计。
	if logged != 0 {
		t.Fatalf("logout audit rows = %d, want 0 when no live session", logged)
	}
}
