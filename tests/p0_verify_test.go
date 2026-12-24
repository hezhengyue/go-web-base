package tests

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/your-org/go-web-base/internal/config"
	"github.com/your-org/go-web-base/internal/platform/security"
	"github.com/your-org/go-web-base/internal/platform/session"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
	"github.com/your-org/go-web-base/internal/web/applayout"
	"github.com/your-org/go-web-base/internal/web/middleware"
)

func makeSession(t *testing.T, db *sql.DB, cfg config.Config, username string) (*http.Cookie, string) {
	t.Helper()
	ctx := context.Background()
	q := store.New(db)
	user, err := q.GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	sm := session.New(q, db, cfg.SessionTTL, cfg.CookieSecure, cfg.Addr)
	token, csrf, err := sm.Create(ctx, user.ID, "127.0.0.1", "test-agent")
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sm.CookieName(), Value: token}, csrf
}

func TestP0ViewerCannotOpenWriteForms(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	now := time.Now().Unix()
	reader, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "reader1", DisplayName: "只读用户", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// 「只读」由权限点组合表达：users:read 只能看列表，
	// 没有 users:write 就看不到新建、重置密码、分配角色的入口。
	roleID, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "只读用户", Permissions: []string{"users:read"}, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: reader.ID, RoleID: roleID}); err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "reader1")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/admin/users/new", "/admin/users/1/roles", "/admin/users/1/password"} {
		rec := request(h, http.MethodGet, path, nil, cookie, "", false)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("reader GET %s = %d, want 403", path, rec.Code)
		}
	}
	list := request(h, http.MethodGet, "/admin/users", nil, cookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("reader GET /admin/users = %d", list.Code)
	}
	userID := strconv.FormatInt(reader.ID, 10)
	for _, forbidden := range []string{
		"新建用户",
		`href="/admin/users/` + userID + `/roles"`,
		`href="/admin/users/` + userID + `/password"`,
	} {
		if strings.Contains(list.Body.String(), forbidden) {
			t.Fatalf("reader list page still exposes %q", forbidden)
		}
	}
}

func TestP0CreateHTMXRedirect(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{
		"username": {"created1"}, "display_name": {"Created"}, "password": {testPassword},
	}
	rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(form.Encode()), cookie, csrf, true)
	if rec.Code != http.StatusNoContent || rec.Header().Get("HX-Redirect") != "/admin/users" {
		t.Fatalf("create HTMX = %d, HX-Redirect=%q, body=%s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "<!doctype") {
		t.Fatal("HTMX create swapped a full document")
	}
}

func TestP0LayoutHTMXConfig(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	var buf bytes.Buffer
	if err := applayout.Page("t", "/", session.SessionInfo{}, okComponent("x")).Render(req.Context(), &buf); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	if !strings.Contains(html, `name="htmx-config"`) {
		t.Fatalf("no htmx-config meta: %s", html)
	}
	if !strings.Contains(html, "422") || !strings.Contains(html, "swap") {
		t.Fatalf("htmx-config does not handle 422: %s", html)
	}
}

func TestP0LimiterPerKeyRejectionDoesNotDrainGlobal(t *testing.T) {
	l := middleware.NewBoundedLimiter(1, 1, 16)
	for i := 0; i < 200; i++ {
		l.Allow("attacker")
	}
	if !l.Allow("victim") {
		t.Fatal("rejected key drained the global bucket")
	}
}

func TestP0BuildDetailRedactionAndUTF8(t *testing.T) {
	s := security.BuildDetail(map[string]any{
		"must_change_password": true,
		"display_name":         strings.Repeat("中", 250),
	})
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["must_change_password"]; !ok || v != true {
		t.Fatalf("must_change_password = %v", v)
	}
	name, ok := m["display_name"].(string)
	if !ok || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 201 {
		t.Fatalf("display_name was corrupted: %q", name)
	}
}

func TestP0StaticNoIndexAndHeaders(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	dir := request(h, http.MethodGet, "/webui/static/", nil, nil, "", false)
	if dir.Code != http.StatusNotFound || strings.Contains(dir.Body.String(), "htmx.min.js") {
		t.Fatalf("directory index exposed: %d %s", dir.Code, dir.Body.String())
	}
	asset := request(h, http.MethodGet, "/webui/static/css/components.css", nil, nil, "", false)
	if asset.Code != http.StatusOK {
		t.Fatalf("asset = %d", asset.Code)
	}
	if asset.Header().Get("X-Content-Type-Options") != "nosniff" || asset.Header().Get("Cache-Control") == "" {
		t.Fatalf("asset headers = %v", asset.Header())
	}
}

func TestP0CSRFLargeBodyIs413(t *testing.T) {
	db, cfg := newDB(t)
	cfg.MaxBodyBytes = 16
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// No CSRF header: the middleware must parse the form and surface the
	// MaxBytesError as 413 instead of misreporting an invalid token.
	rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(strings.Repeat("x", 64)), cookie, "", false)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body = %d, want 413", rec.Code)
	}
}

func TestP0InvalidStatusIs400(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"next_status": {"bogus"}}
	rec := request(h, http.MethodPost, "/admin/users/1/status", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid status = %d, want 400", rec.Code)
	}
}
