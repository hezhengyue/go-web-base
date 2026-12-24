package tests

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/rbac"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/web/httpx"
	"github.com/your-org/go-web-base/webui/components"
)

type p1Writer struct {
	header    http.Header
	codes     []int
	failWrite bool
}

func (w *p1Writer) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}
func (w *p1Writer) WriteHeader(code int) { w.codes = append(w.codes, code) }
func (w *p1Writer) Write(p []byte) (int, error) {
	if len(w.codes) == 0 {
		w.WriteHeader(http.StatusOK)
	}
	if w.failWrite {
		return 0, errors.New("client disconnected")
	}
	return len(p), nil
}

func TestP1RenderOr500OnlyOnRenderFailure(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	w := &p1Writer{}
	if err := httpx.RenderOr500(w, req, http.StatusOK, failingComponent{}); err == nil {
		t.Fatal("template error was swallowed")
	}
	if len(w.codes) != 1 || w.codes[0] != http.StatusInternalServerError {
		t.Fatalf("render failure statuses = %v, want [500]", w.codes)
	}

	committed := &p1Writer{failWrite: true}
	if err := httpx.RenderOr500(committed, req, http.StatusOK, okComponent("ok")); err == nil {
		t.Fatal("write error was swallowed")
	}
	if len(committed.codes) != 1 || committed.codes[0] != http.StatusOK {
		t.Fatalf("write failure appended a second response: %v", committed.codes)
	}
}

func TestP1LargeBodyIs413OnLoginAndHTMX(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cfg.MaxBodyBytes = 16
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	tooBig := strings.Repeat("x", 64)

	// POST /login bypasses the CSRF middleware entirely.
	loginRec := request(h, http.MethodPost, "/login", strings.NewReader(tooBig), nil, "", false)
	if loginRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("login large body = %d, want 413", loginRec.Code)
	}

	// An htmx POST carries X-CSRF-Token, so the middleware skips ParseForm;
	// the handler must still surface the MaxBytesError as 413.
	req := httptest.NewRequest(http.MethodPost, "/admin/users", strings.NewReader(tooBig))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("htmx large body = %d, want 413", rec.Code)
	}
}

func TestP1UnlistedUsersRouteIs404(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// 没有显式挂载的子路由必须 404，不能意外继承 /admin/users 的宽权限。
	for _, path := range []string{"/admin/users/1/delete-forever", "/admin/users/1/unknown"} {
		if rec := request(h, http.MethodGet, path, nil, cookie, "", false); rec.Code != http.StatusNotFound {
			t.Fatalf("unlisted GET %s = %d, want 404", path, rec.Code)
		}
	}
	// 资料编辑页是本轮新增的显式路由，管理员应当能打开。
	if rec := request(h, http.MethodGet, "/admin/users/1/edit", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/users/1/edit = %d, want 200", rec.Code)
	}
}

func TestP1SamePasswordRejected(t *testing.T) {
	db, cfg := newDB(t)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"current_password": {testPassword}, "new_password": {testPassword}, "new_password_confirm": {testPassword}}
	rec := request(h, http.MethodPost, "/account/password", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("same password = %d, want 400", rec.Code)
	}
}

func TestP1PasswordConfirmationMismatchRejected(t *testing.T) {
	db, cfg := newDB(t)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"current_password":     {testPassword},
		"new_password":         {"brand-new-strong-password-456"},
		"new_password_confirm": {"brand-new-strong-password-457"},
	}
	rec := request(h, http.MethodPost, "/account/password", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched confirmation = %d, want 400", rec.Code)
	}
}

func TestP1LoginNormalisesUsernameAndClearsLoginCookie(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/login", nil))
	match := csrfField.FindSubmatch(getRec.Body.Bytes())
	if len(match) != 2 {
		t.Fatal("login form has no csrf field")
	}
	var loginCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if strings.Contains(c.Name, "login_csrf") {
			loginCookie = c
		}
	}
	form := url.Values{
		"username": {"  admin  "}, "password": {testPassword}, "_csrf": {string(match[1])},
	}
	post := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(loginCookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, post)
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("login with padded username = %d: %s", postRec.Code, postRec.Body.String())
	}
	var cleared *http.Cookie
	for _, c := range postRec.Result().Cookies() {
		if strings.Contains(c.Name, "login_csrf") {
			cleared = c
		}
	}
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatal("one-time login csrf cookie was not expired")
	}
}

func TestP1EditFormsUseHTMXEndToEnd(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	rolesPage := request(h, http.MethodGet, "/admin/users/1/roles", nil, cookie, "", false)
	if rolesPage.Code != http.StatusOK || !strings.Contains(rolesPage.Body.String(), `hx-post="/admin/users/1/roles"`) {
		t.Fatalf("roles form is not htmx-enabled: %d", rolesPage.Code)
	}
	resetPage := request(h, http.MethodGet, "/admin/users/1/password", nil, cookie, "", false)
	if resetPage.Code != http.StatusOK || !strings.Contains(resetPage.Body.String(), `hx-post="/admin/users/1/password"`) {
		t.Fatalf("reset form is not htmx-enabled: %d", resetPage.Code)
	}

	ok := request(h, http.MethodPost, "/admin/users/1/roles",
		strings.NewReader(url.Values{"role_id": {strconv.FormatInt(roleIDByName(t, store.New(db), rbac.SystemAdminCode), 10)}}.Encode()), cookie, csrf, true)
	if ok.Code != http.StatusNoContent || ok.Header().Get("HX-Redirect") != "/admin/users" {
		t.Fatalf("htmx roles success = %d, HX-Redirect=%q", ok.Code, ok.Header().Get("HX-Redirect"))
	}

	bad := request(h, http.MethodPost, "/admin/users/1/password",
		strings.NewReader(url.Values{"password": {"weak"}}.Encode()), cookie, csrf, true)
	if bad.Code != http.StatusUnprocessableEntity ||
		strings.Contains(bad.Body.String(), "<!doctype") ||
		!strings.Contains(bad.Body.String(), `id="form-errors"`) {
		t.Fatalf("htmx validation error = %d, body=%s", bad.Code, bad.Body.String())
	}
}

// 审计时间按本地时区渲染为 YYYY-MM-DD HH:MM:SS。
var timeFormatRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}`)

func TestP1AuditReadableCompactAndComplete(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	page := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	if page.Code != http.StatusOK || !timeFormatRe.MatchString(page.Body.String()) {
		t.Fatalf("audit timestamps are not formatted: %d", page.Code)
	}
	if links := components.PaginationWindow(500, 10000); len(links) > 12 {
		t.Fatalf("pagination window rendered %d links", len(links))
	}

	// 一个没有角色的账号请求系统管理页会被 403 拦下，同时产生一条授权失败
	// 审计；IP 与 UA 必须落库。
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()
	if _, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "viewer2", DisplayName: "Viewer", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	viewerCookie, _ := makeSession(t, db, cfg, "viewer2")
	req := httptest.NewRequest(http.MethodGet, "/admin/users/new", nil)
	req.AddCookie(viewerCookie)
	req.Header.Set("User-Agent", "p1-test-agent")
	denied := httptest.NewRecorder()
	h.ServeHTTP(denied, req)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("viewer denied = %d", denied.Code)
	}
	var ip, ua string
	if err := db.QueryRowContext(ctx,
		`SELECT ip, user_agent FROM audit_logs WHERE action = 'access' AND outcome = 'failure' ORDER BY id DESC LIMIT 1`,
	).Scan(&ip, &ua); err != nil {
		t.Fatal(err)
	}
	if ip == "" || ua != "p1-test-agent" {
		t.Fatalf("denial audit incomplete: ip=%q ua=%q", ip, ua)
	}
}

func TestP1HSTSOnlyWithSecureCookies(t *testing.T) {
	db, cfg := newDB(t)
	plain, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	if got := request(plain, http.MethodGet, "/login", nil, nil, "", false).Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("HSTS emitted in dev: %q", got)
	}
	cfg.CookieSecure = true
	secure, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	got := request(secure, http.MethodGet, "/login", nil, nil, "", false).Header().Get("Strict-Transport-Security")
	if got != "max-age=31536000" {
		t.Fatalf("HSTS = %q", got)
	}
	if strings.Contains(got, "includeSubDomains") {
		t.Fatalf("HSTS must not extend to subdomains by default: %q", got)
	}
}

// The display name is validated against its trimmed form, so the stored value
// must be trimmed too — otherwise whitespace leaks into the database and into
// every page that renders it.
func TestV1DisplayNameIsTrimmedOnCreate(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"username":     {"trimmed"},
		"display_name": {"  Alice Smith  "},
		"password":     {testPassword},
	}
	rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create user = %d: %s", rec.Code, rec.Body.String())
	}
	var got string
	if err := db.QueryRowContext(context.Background(),
		`SELECT display_name FROM users WHERE username = 'trimmed'`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "Alice Smith" {
		t.Fatalf("stored display_name = %q, want %q", got, "Alice Smith")
	}
}

// htmx requests must never receive a full HTML document, and the obsolete
// HX-Retarget header must not come back.
func TestV1ErrorReturnsFragmentForHTMX(t *testing.T) {
	htmxReq := httptest.NewRequest(http.MethodPost, "/admin/users", nil)
	htmxReq.Header.Set("HX-Request", "true")
	htmxRec := httptest.NewRecorder()
	httpx.Error(htmxRec, htmxReq, http.StatusForbidden, `forbidden <b>bad</b>`)

	if got := htmxRec.Header().Get("HX-Retarget"); got != "" {
		t.Fatalf("HX-Retarget came back: %q", got)
	}
	if got := htmxRec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("content type = %q", got)
	}
	fragment := htmxRec.Body.String()
	for _, forbidden := range []string{"<!doctype", "<html", "<head", "<b>bad</b>"} {
		if strings.Contains(fragment, forbidden) {
			t.Fatalf("htmx error fragment contains %q: %s", forbidden, fragment)
		}
	}
	if !strings.Contains(fragment, `id="form-errors"`) ||
		!strings.Contains(fragment, `role="alert"`) ||
		!strings.Contains(fragment, "&lt;b&gt;bad&lt;/b&gt;") {
		t.Fatalf("unexpected htmx error fragment: %s", fragment)
	}

	plainRec := httptest.NewRecorder()
	httpx.Error(plainRec, httptest.NewRequest(http.MethodGet, "/missing", nil),
		http.StatusNotFound, "not found")
	if !strings.Contains(plainRec.Body.String(), "<!doctype html>") {
		t.Fatalf("plain error lost its document: %s", plainRec.Body.String())
	}
}
