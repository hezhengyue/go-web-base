package tests

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/settings"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/users"
	"github.com/your-org/go-web-base/internal/web/applayout"
)

// 启动时补齐默认项：空库写入全部登记键，重复执行不会多写、也不会覆盖改过的值。
func TestSettingsEnsureDefaultsSeedsRegisteredKeys(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	added, err := settings.EnsureDefaults(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	defs := settings.Definitions()
	if added != len(defs) {
		t.Fatalf("seeded %d rows, want %d", added, len(defs))
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM app_settings`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != len(defs) {
		t.Fatalf("app_settings rows = %d, want %d", rows, len(defs))
	}

	// 管理员改过的值必须保留：再跑一次只补缺，不改已有行。
	mustExec(t, db, `UPDATE app_settings SET value = '保留值' WHERE key = 'site_name'`)
	again, err := settings.EnsureDefaults(ctx, q, nil)
	if err != nil {
		t.Fatal(err)
	}
	if again != 0 {
		t.Fatalf("second seed added %d rows, want 0", again)
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'site_name'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "保留值" {
		t.Fatalf("existing value overwritten: %q", stored)
	}
}

// 测试发信属于邮件服务，必须渲染在同一个分组卡片里；否则以后新增分组时，
// 测试表单会和 SMTP 配置被拆到两处。
func TestSettingsTestMailCardInsideMailGroup(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	rec := request(h, http.MethodGet, "/admin/settings", nil, cookie, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("settings GET = %d", rec.Code)
	}
	body := rec.Body.String()
	heading := "<h2>" + settings.GroupMail + "</h2>"
	at := strings.Index(body, heading)
	if at < 0 {
		t.Fatal("settings page is missing the mail group")
	}
	start := strings.LastIndex(body[:at], "<section")
	end := strings.Index(body[at:], "</section>")
	if start < 0 || end < 0 {
		t.Fatal("cannot locate the mail group card")
	}
	card := body[start : at+end]
	if !strings.Contains(card, "mail_test_to") || !strings.Contains(card, "测试发信") {
		t.Fatal("test-mail form must live inside the mail service card")
	}
}

// settings:read 能看到表单，没有 settings:write 保存被 403 拦下。
func TestSettingsPermissions(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	q := store.New(db)

	roleID, err := users.CreateRoleTx(ctx, db, q, nil, users.RoleInput{
		Name: "设置查看", Permissions: []string{"settings:read"}, Actor: adminActor(),
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	reader, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "setreader", DisplayName: "设置查看", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AssignUserRole(ctx, store.AssignUserRoleParams{UserID: reader.ID, RoleID: roleID}); err != nil {
		t.Fatal(err)
	}
	readerCookie, readerCSRF := makeSession(t, db, cfg, "setreader")

	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	if rec := request(h, http.MethodGet, "/admin/settings", nil, readerCookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("settings reader GET = %d", rec.Code)
	}
	form := url.Values{"site_name": {"x"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), readerCookie, readerCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("settings reader POST = %d, want 403", rec.Code)
	}
	if rec := request(h, http.MethodPost, "/admin/settings/reset", nil, readerCookie, readerCSRF, false); rec.Code != http.StatusForbidden {
		t.Fatalf("settings reader reset = %d, want 403", rec.Code)
	}

	// 没有角色的账号一个权限点都没有，连设置页的读都不行。
	if _, err := q.CreateUser(ctx, store.CreateUserParams{
		Username: "setplain", DisplayName: "普通", PasswordHash: "unused",
		Status: "active", MustChangePassword: 0, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	plainCookie, _ := makeSession(t, db, cfg, "setplain")
	if rec := request(h, http.MethodGet, "/admin/settings", nil, plainCookie, "", false); rec.Code != http.StatusForbidden {
		t.Fatalf("plain GET settings = %d, want 403", rec.Code)
	}
}

// 保存后：落库、进程内缓存与站点名刷新、写一条审计。
func TestSettingsSaveAppliesImmediately(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { applayout.SetSiteName("GoWeb") })

	form := url.Values{"site_name": {"示例站点"}}
	rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/settings" {
		t.Fatalf("save settings = %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}

	var stored string
	if err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'site_name'`).Scan(&stored); err != nil || stored != "示例站点" {
		t.Fatalf("site_name stored = %q, %v", stored, err)
	}
	// 品牌名立即生效（布局读的是进程内缓存），且只在顶栏出现一次。
	dash := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if dash.Code != http.StatusOK || !strings.Contains(dash.Body.String(), `<span class="appbar-name">示例站点</span>`) {
		t.Fatalf("account brand not refreshed: %d", dash.Code)
	}
	if strings.Contains(dash.Body.String(), `<span class="brand">`) ||
		strings.Count(dash.Body.String(), `<span class="appbar-name">示例站点</span>`) != 1 {
		t.Fatalf("site name/logo rendered more than once on the dashboard")
	}
	// 登录页保持干净：公告与联系方式两个配置项已下线。
	login := request(h, http.MethodGet, "/login", nil, nil, "", false)
	body := login.Body.String()
	for _, gone := range []string{"login_notice", "contact_email", "遇到问题请联系"} {
		if strings.Contains(body, gone) {
			t.Fatalf("login page still renders %q", gone)
		}
	}

	var auditCount int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_logs WHERE module = 'settings' AND action = 'update' AND actor_name = 'admin'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("settings audit rows = %d, want 1", auditCount)
	}

	// 再次保存同样的内容不应产生第二条审计（没有变化就不记录）。
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("resave settings = %d", rec.Code)
	}
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_logs WHERE module = 'settings' AND action = 'update'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("no-op save wrote audit rows: %d", auditCount)
	}
}

// 站点名称留空表示恢复默认值（与帮助文案一致），超长仍被拒且库内保持原值。
func TestSettingsValidation(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	// 先改成一个自定义名称，再用空白提交，应当回退为默认的 GoWeb。
	custom := url.Values{"site_name": {"内部管理台"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(custom.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("custom site_name = %d", rec.Code)
	}
	empty := url.Values{"site_name": {"   "}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(empty.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("empty site_name = %d, want 303 (fallback to default)", rec.Code)
	}
	var stored string
	if err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'site_name'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "GoWeb" {
		t.Fatalf("empty site_name stored %q, want default GoWeb", stored)
	}

	long := url.Values{"site_name": {strings.Repeat("名", 33)}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(long.Encode()), cookie, csrf, false); rec.Code != http.StatusBadRequest {
		t.Fatalf("overlong site_name = %d, want 400", rec.Code)
	}
	if err := db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'site_name'`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "GoWeb" {
		t.Fatalf("invalid save changed value to %q", stored)
	}
	// 导航项：管理员能看到「系统设置」。
	dash := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if !strings.Contains(dash.Body.String(), "系统设置") {
		t.Fatal("admin nav is missing 系统设置")
	}
}

// 恢复默认会清空已登记配置行，页面与进程内缓存都回到代码默认值，并写 reset 审计。
func TestSettingsResetDefaults(t *testing.T) {
	db, cfg := newDB(t)
	ctx := context.Background()
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { applayout.SetSiteName("GoWeb") })

	form := url.Values{
		"site_name":            {"临时站点"},
		"login_ip_whitelist":   {"192.0.2.0/24"},
		"login_lock_threshold": {"3"},
		"login_lock_minutes":   {"30"},
	}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("seed settings = %d %s", rec.Code, rec.Body.String())
	}

	reset := request(h, http.MethodPost, "/admin/settings/reset", nil, cookie, csrf, false)
	if reset.Code != http.StatusSeeOther || reset.Header().Get("Location") != "/admin/settings" {
		t.Fatalf("reset settings = %d %q %s", reset.Code, reset.Header().Get("Location"), reset.Body.String())
	}

	var rows int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM app_settings WHERE key IN
		 ('site_name', 'login_ip_whitelist', 'login_lock_threshold', 'login_lock_minutes')`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("app_settings rows after reset = %d, want 0", rows)
	}

	page := request(h, http.MethodGet, "/admin/settings", nil, cookie, "", false)
	body := page.Body.String()
	for _, want := range []string{
		`id="settings-form"`,
		`name="site_name" type="text" value="GoWeb"`,
		`name="login_lock_threshold" type="number" min="0" max="100" step="1" value="5"`,
		`name="login_lock_minutes" type="number" min="0" max="10080" step="1" value="15"`,
		`action="/admin/settings/reset"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("settings page after reset missing %q", want)
		}
	}

	var auditCount int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_logs WHERE module = 'settings' AND action = 'reset' AND actor_name = 'admin'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("settings reset audit rows = %d, want 1", auditCount)
	}
}

// 设置页按功能分组：组标题顺序固定，每项配置只出现在自己的组里，
// 普通输入通过 form 属性归属到顶部的 settings-form。
func TestSettingsPageGroups(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := login(t, h, db, "admin", testPassword)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	page := request(h, http.MethodGet, "/admin/settings", nil, cookie, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("settings page = %d", page.Code)
	}
	body := page.Body.String()
	groups := []string{"站点与品牌", "登录防护", "口令策略", "会话安全", "审计日志"}
	pos := -1
	for _, g := range groups {
		at := strings.Index(body, "<h2>"+g+"</h2>")
		if at < 0 {
			t.Fatalf("settings page missing group %q", g)
		}
		if at < pos {
			t.Fatalf("group %q rendered out of order", g)
		}
		pos = at
	}
	// 口令类别是四个复选框，勾选表示该类必须出现；默认不含符号。
	for _, want := range []string{
		`name="password_classes" value="upper"`,
		`name="password_classes" value="lower"`,
		`name="password_classes" value="digit"`,
		`name="password_classes" value="symbol"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("settings page missing class checkbox %q", want)
		}
	}
	if strings.Contains(body, "password_min_classes") {
		t.Fatal("settings page still renders removed password_min_classes field")
	}
	// 普通输入项和图片文件都挂在同一张 multipart 表单上，点保存才一起提交。
	for _, want := range []string{
		`name="site_name" type="text" value="GoWeb"`,
		`name="login_lock_threshold" type="number" min="0" max="100" step="1" value="5"`,
		`name="password_valid_days" type="number" min="0" max="3650" step="1" value="90"`,
		`name="session_idle_minutes" type="number" min="0" max="1440" step="1" value="30"`,
		`form="settings-form"`,
		`action="/admin/settings" enctype="multipart/form-data"`,
		`name="site_logo_file"`,
		`name="site_favicon_file"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("settings page missing %q", want)
		}
	}
	if !strings.Contains(body, "实际退出可能额外延后最多 1 分钟") {
		t.Fatal("settings page missing idle timeout grace description")
	}
	// 左侧分组导航已移除：设置页改为单列，只保留按顺序渲染的分组卡片。
	if strings.Contains(body, `class="settings-nav"`) {
		t.Fatal("settings page still renders removed left group navigation")
	}
	if strings.Contains(body, `class="settings-tip muted"`) {
		t.Fatal("settings page still renders removed settings-tip")
	}
	if !strings.Contains(body, `id="settings-group-0"`) {
		t.Fatal("settings page missing group card anchor id")
	}
}

// 校验失败重渲染时，复选框必须保留用户刚才的勾选，而不是被兜底隐藏字段的
// 空值覆盖。
func TestSettingsValidationKeepsClassCheckboxes(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	form := url.Values{
		"password_min_length": {"999"}, // 越界，触发 400 重渲染
		"password_classes":    {"upper", "lower"},
	}
	rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid settings = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`name="password_classes" value="upper" checked`,
		`name="password_classes" value="lower" checked`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("re-rendered form lost checked class %q", want)
		}
	}
	if strings.Contains(body, `name="password_classes" value="symbol" checked`) {
		t.Fatal("re-rendered form invented a symbol check")
	}
}
