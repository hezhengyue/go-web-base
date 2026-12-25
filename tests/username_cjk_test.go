package tests

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/internal/users"
)

// 中文用户名要能建号、能登录、能在页面上原样显示：
// SQLite 用 BINARY 排序规则做 username = ? 精确匹配，UTF-8 原样存原样查。
func TestChineseUsernameCanLogin(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	const name = "张三"
	if _, err := users.CreateUserTx(ctx, db, q, nil, users.CreateUserInput{
		Username: name, DisplayName: "张三（信息中心）", Password: testPassword,
		SkipFirstLoginChange: true, Actor: adminActor(),
	}); err != nil {
		t.Fatalf("CreateUserTx(%q) = %v", name, err)
	}

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	rec := postLogin(t, h, name, testPassword, "go-test")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("login as %q = %d, want 303; body=%s", name, rec.Code, rec.Body.String())
	}

	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if strings.Contains(c.Name, "session") {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("login did not issue a session cookie")
	}
	page := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /account = %d, want 200", page.Code)
	}
	if !strings.Contains(page.Body.String(), name) {
		t.Fatalf("account page does not show username %q", name)
	}
}
