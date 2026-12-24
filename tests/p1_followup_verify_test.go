package tests

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/store"
)

// 会话被撤销后，CSRF 中间件必须给 HTMX 写请求 HX-Redirect；纯文本 403 在
// htmx-config 的 4xx 规则下不会 swap，用户会以为按钮没反应。
func TestP1ExpiredSessionRedirectsHTMXToLogin(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := login(t, h, db, "admin", testPassword)
	mustExec(t, db, `DELETE FROM sessions WHERE token_hash = ?`, security.SHA256Hex(cookie.Value))

	htmx := request(h, http.MethodPost, "/logout", nil, cookie, csrf, true)
	if htmx.Code != http.StatusForbidden || htmx.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("expired htmx session = %d, HX-Redirect=%q", htmx.Code, htmx.Header().Get("HX-Redirect"))
	}

	plain := request(h, http.MethodPost, "/logout", nil, cookie, csrf, false)
	if plain.Code != http.StatusSeeOther || plain.Header().Get("Location") != "/login" {
		t.Fatalf("expired plain session = %d, Location=%q", plain.Code, plain.Header().Get("Location"))
	}
}

// Require 与 RequireAdmin 的 403 片段在 HTMX 下进不了 DOM，必须通过
// HX-Trigger 发一条常驻错误 Toast；普通请求不该带这个头。
func TestP1ForbiddenHTMXShowsToast(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()
	if _, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "plain4", DisplayName: "无角色账号", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "plain4")

	for _, path := range []string{"/admin/audit", "/admin/roles"} {
		rec := request(h, http.MethodGet, path, nil, cookie, "", true)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403", path, rec.Code)
		}
		trigger := rec.Header().Get("HX-Trigger")
		if !strings.Contains(trigger, `"webui:toast"`) || !strings.Contains(trigger, `"tone":"error"`) {
			t.Fatalf("%s htmx 403 has no error toast trigger: %q", path, trigger)
		}
		if !strings.Contains(trigger, `"duration":0`) {
			t.Fatalf("%s htmx 403 toast should persist: %q", path, trigger)
		}
	}

	plain := request(h, http.MethodGet, "/admin/audit", nil, cookie, "", false)
	if plain.Code != http.StatusForbidden || plain.Header().Get("HX-Trigger") != "" {
		t.Fatalf("plain 403 = %d, HX-Trigger=%q", plain.Code, plain.Header().Get("HX-Trigger"))
	}
}
