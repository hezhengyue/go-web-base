package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"goweb/internal/store"
	"goweb/internal/users"
)

// 写操作成功后要有可见反馈：跳转回来的页面显示一次绿色提示，并立刻把提示
// cookie 清掉，刷新不会重复出现。
func TestFlashMessageShownOnce(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	form := strings.NewReader("username=flashuser&display_name=Flash&password=" + testPassword)
	rec := request(h, http.MethodPost, "/admin/users", form, cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create user = %d %s", rec.Code, rec.Body.String())
	}
	flashCookie := cookieNamed(rec, "gw_flash")
	if flashCookie == nil || flashCookie.Value == "" {
		t.Fatal("successful create did not set a flash cookie")
	}

	// 带上提示 cookie 访问列表页，模拟浏览器的下一次页面请求。
	page := requestExtraCookies(h, http.MethodGet, "/admin/users", []*http.Cookie{cookie, flashCookie})
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "用户创建成功") {
		t.Fatalf("flash not rendered: %d", page.Code)
	}
	// 页面响应里必须带“立即过期”的清除指令，保证只展示一次。
	cleared := cookieNamed(page, "gw_flash")
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatal("flash cookie was not cleared after rendering")
	}
}

// 第一次登录（must_change_password=1）时，个人中心要明确告诉用户先改密码。
func TestAccountWarnsForcedPasswordChange(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: "firstlogin", DisplayName: "First", Password: testPassword, Actor: adminActor(),
	}); err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "firstlogin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	rec := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("account = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"请先设置新密码", "临时密码", "修改密码"} {
		if !strings.Contains(body, want) {
			t.Fatalf("account page missing %q", want)
		}
	}
}

// 重置密码可以选择是否要求下次登录改密：默认要求，选“否”则直接作为长期密码。
func TestResetPasswordHonoursForceChangeChoice(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	target, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "resetme", DisplayName: "Reset", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/admin/users/" + strconv.FormatInt(target.ID, 10) + "/password"

	// 不勾选（表单不带该字段）：新密码直接长期有效。
	body := strings.NewReader("password=long-term-password-123")
	if rec := request(h, http.MethodPost, path, body, cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("reset without force = %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := q.GetUserByID(ctx, target.ID); got.MustChangePassword != 0 {
		t.Fatalf("must_change = %d, want 0", got.MustChangePassword)
	}

	// 勾选“下次登录要求修改密码”。
	body = strings.NewReader("password=temp-password-456789&must_change=1")
	if rec := request(h, http.MethodPost, path, body, cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("reset with force = %d %s", rec.Code, rec.Body.String())
	}
	if got, _ := q.GetUserByID(ctx, target.ID); got.MustChangePassword != 1 {
		t.Fatalf("must_change = %d, want 1", got.MustChangePassword)
	}
}

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func requestExtraCookies(h http.Handler, method, path string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for _, c := range cookies {
		if c != nil {
			req.AddCookie(c)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
