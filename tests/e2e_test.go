package tests

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
)

var csrfField = regexp.MustCompile(`name="_csrf" value="([^"]+)"`)

// login performs the two-step anonymous-token + credential flow and returns
// the session cookie and its session-bound CSRF token.
func login(t *testing.T, h http.Handler, db *sql.DB, username, password string) (*http.Cookie, string) {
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

	form := url.Values{
		"username": {username}, "password": {password}, "_csrf": {string(match[1])},
	}
	post := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(loginCookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, post)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("login status = %d body=%s", postRec.Code, postRec.Body.String())
	}
	if loc := postRec.Header().Get("Location"); loc != "/account" {
		t.Fatalf("login landed on %q, want /account", loc)
	}
	var sessionCookie *http.Cookie
	for _, c := range postRec.Result().Cookies() {
		if strings.Contains(c.Name, "session") && !strings.Contains(c.Name, "csrf") {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("login did not issue a session cookie")
	}
	var csrf string
	if err := db.QueryRowContext(context.Background(),
		`SELECT csrf_token FROM sessions WHERE token_hash = ?`, security.SHA256Hex(sessionCookie.Value)).Scan(&csrf); err != nil {
		t.Fatalf("lookup session csrf: %v", err)
	}
	return sessionCookie, csrf
}

func request(h http.Handler, method, path string, body io.Reader, c *http.Cookie, csrf string, htmx bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c != nil {
		req.AddCookie(c)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthProbes(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// 公共路径不进业务限流，但必须有请求 ID、访问日志与统一 panic 兜底
	// 所用的公共中间件链（X-Request-ID 由该链写入）。
	for _, path := range []string{
		"/healthz", "/readyz", "/app-static/settings.js", "/favicon.ico",
	} {
		rec := request(h, http.MethodGet, path, nil, nil, "", false)
		if path == "/favicon.ico" {
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s = %d, want 404 without a configured favicon", path, rec.Code)
			}
		} else if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", path, rec.Code)
		}
		if rec.Header().Get("X-Request-ID") == "" {
			t.Fatalf("%s missing X-Request-ID: public chain not applied", path)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s missing security headers", path)
		}
	}
}

func TestUnauthenticatedRedirect(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	rec := request(h, http.MethodGet, "/account", nil, nil, "", false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRootRedirectsToAccount(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	anon := request(h, http.MethodGet, "/", nil, nil, "", false)
	if anon.Code != http.StatusSeeOther || anon.Header().Get("Location") != "/login" {
		t.Fatalf("anonymous root = %d %q", anon.Code, anon.Header().Get("Location"))
	}
	cookie, _ := login(t, h, db, "admin", testPassword)
	rec := request(h, http.MethodGet, "/", nil, cookie, "", false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account" {
		t.Fatalf("signed-in root = %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestForcedPasswordChangeRedirect(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := login(t, h, db, "admin", testPassword)
	rec := request(h, http.MethodGet, "/admin/users", nil, cookie, "", false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account" {
		t.Fatalf("forced password change: %d %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestCSRFAndCrossOriginRejection(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)

	form := url.Values{"username": {"someone"}, "display_name": {"Someone"}, "password": {testPassword}}
	missing := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, "", false)
	if missing.Code != http.StatusForbidden {
		t.Fatalf("missing csrf = %d", missing.Code)
	}
	wrong := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, "wrong-token", false)
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("wrong csrf = %d", wrong.Code)
	}
	good := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, csrf, false)
	if good.Code != http.StatusSeeOther {
		t.Fatalf("valid csrf = %d %s", good.Code, good.Body.String())
	}

	// The standard-library cross-origin guard must reject a hostile Origin.
	cross := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=admin"))
	cross.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cross.Header.Set("Origin", "https://evil.example")
	crossRec := httptest.NewRecorder()
	h.ServeHTTP(crossRec, cross)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST = %d", crossRec.Code)
	}
}

func TestRBACForbidden(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := store.New(db)
	// 没有任何角色的账号可以登录、可以进个人中心，但打不开系统管理区。
	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "nobody1", DisplayName: "Nobody", Password: testPassword,
		Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	cookie, _ := login(t, h, db, "nobody1", testPassword)
	// 新账号拿的是临时密码，首次登录被强制引导到个人中心改密。
	forced := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	if forced.Code != http.StatusSeeOther || forced.Header().Get("Location") != "/account" {
		t.Fatalf("fresh account not forced to change password: %d %q", forced.Code, forced.Header().Get("Location"))
	}
	// 改密后再看 RBAC：没有角色就进不了系统管理区。
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'nobody1'`)
	rec := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no-role user accessing audit = %d", rec.Code)
	}
}

func TestHTMXFormErrorAndPaginationPreserved(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)

	bad := url.Values{"username": {"baduser"}, "display_name": {"Bad"}, "password": {"short"}}
	rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(bad.Encode()), cookie, csrf, true)
	if rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "id=\"form-errors\"") {
		t.Fatalf("htmx validation: %d %s", rec.Code, rec.Body.String())
	}

	// Create enough users for two pages, all matching one search keyword.
	for i := 0; i < 12; i++ {
		body := url.Values{
			"username":     {"paged" + string(rune('a'+i))},
			"display_name": {"Paged " + string(rune('A'+i))},
			"password":     {testPassword},
		}
		r := request(h, http.MethodPost, "/admin/users", strings.NewReader(body.Encode()), cookie, csrf, false)
		if r.Code != http.StatusSeeOther {
			t.Fatalf("create paged user %d: %d %s", i, r.Code, r.Body.String())
		}
	}
	list := request(h, http.MethodGet, "/admin/users?q=paged&status=active&page=1", nil, cookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("list = %d", list.Code)
	}
	body := list.Body.String()
	if !strings.Contains(body, "q=paged") || !strings.Contains(body, "status=active") {
		t.Fatalf("pagination lost filters: %s", body)
	}
}

func TestChangePasswordRotatesSession(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	oldCookie, csrf := login(t, h, db, "admin", testPassword)

	const newPassword = "Brand-new-strong-password-456"
	body := url.Values{"current_password": {testPassword}, "new_password": {newPassword}, "new_password_confirm": {newPassword}}
	rec := request(h, http.MethodPost, "/account/password", strings.NewReader(body.Encode()), oldCookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("change password = %d %s", rec.Code, rec.Body.String())
	}
	var newCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if strings.Contains(c.Name, "session") && !strings.Contains(c.Name, "csrf") {
			newCookie = c
		}
	}
	if newCookie == nil || newCookie.Value == oldCookie.Value {
		t.Fatal("no fresh session cookie was issued")
	}
	old := request(h, http.MethodGet, "/account", nil, oldCookie, "", false)
	if old.Code != http.StatusSeeOther || old.Header().Get("Location") != "/login" {
		t.Fatalf("old session survived: %d %q", old.Code, old.Header().Get("Location"))
	}
	fresh := request(h, http.MethodGet, "/account", nil, newCookie, "", false)
	if fresh.Code != http.StatusOK {
		t.Fatalf("new session rejected: %d", fresh.Code)
	}
	var hash string
	if err := db.QueryRowContext(context.Background(),
		`SELECT password_hash FROM users WHERE username = 'admin'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !security.VerifyPassword(hash, newPassword) {
		t.Fatal("new password was not persisted")
	}
	login(t, h, db, "admin", newPassword)
}

func TestAdminResetPasswordKicksUserOffline(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := store.New(db)
	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "kickme", DisplayName: "Kick Me", Password: testPassword,
		RoleID: roleIDByName(t, q, testOperatorCode), Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	victimCookie, _ := login(t, h, db, "kickme", testPassword)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	adminCookie, adminCSRF := login(t, h, db, "admin", testPassword)

	const resetPassword = "Reset-strong-password-789"
	// 勾选“下次登录要求修改密码”，重置后的密码才是临时密码。
	form := url.Values{"password": {resetPassword}, "must_change": {"1"}}
	rec := request(h, http.MethodPost, userPathForTest(id, "password"),
		strings.NewReader(form.Encode()), adminCookie, adminCSRF, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reset password = %d %s", rec.Code, rec.Body.String())
	}
	dead := request(h, http.MethodGet, "/account", nil, victimCookie, "", false)
	if dead.Code != http.StatusSeeOther || dead.Header().Get("Location") != "/login" {
		t.Fatalf("victim session survived reset: %d %q", dead.Code, dead.Header().Get("Location"))
	}
	newCookie, _ := login(t, h, db, "kickme", resetPassword)
	forced := request(h, http.MethodGet, "/account", nil, newCookie, "", false)
	if forced.Code != http.StatusOK || !strings.Contains(forced.Body.String(), "请先设置新密码") {
		t.Fatalf("reset did not force password change: %d", forced.Code)
	}
}

func TestRoleAssignmentAndRoleListing(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := store.New(db)
	id, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "roleuser", DisplayName: "Role User", Password: testPassword,
		RoleID: roleIDByName(t, q, testOperatorCode), Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)

	formPage := request(h, http.MethodGet, userPathForTest(id, "roles"), nil, cookie, "", false)
	if formPage.Code != http.StatusOK || !strings.Contains(formPage.Body.String(), "业务管理员") {
		t.Fatalf("role form = %d %s", formPage.Code, formPage.Body.String())
	}
	// 单选：一次只能设置一个角色，重复保存是覆盖而不是叠加。
	form := url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, q, rbac.SystemAdminCode), 10)}}
	save := request(h, http.MethodPost, userPathForTest(id, "roles"),
		strings.NewReader(form.Encode()), cookie, csrf, false)
	if save.Code != http.StatusSeeOther {
		t.Fatalf("save role = %d %s", save.Code, save.Body.String())
	}
	if got := roleNameOf(t, q, id); got != "超级管理员" {
		t.Fatalf("assigned role = %q, want 超级管理员", got)
	}
	roles := request(h, http.MethodGet, "/admin/roles", nil, cookie, "", false)
	if roles.Code != http.StatusOK {
		t.Fatalf("role listing = %d %s", roles.Code, roles.Body.String())
	}
	// 角色页现在是可管理的：列表展示内置角色，并提供新建入口。
	for _, want := range []string{"超级管理员", "业务管理员", `href="/admin/roles/new"`} {
		if !strings.Contains(roles.Body.String(), want) {
			t.Fatalf("role listing missing %q", want)
		}
	}
}

func userPathForTest(id int64, action string) string {
	return "/admin/users/" + strconv.FormatInt(id, 10) + "/" + action
}
