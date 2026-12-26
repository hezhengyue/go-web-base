package main

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/baseapp"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
)

var csrfField = regexp.MustCompile(`name="_csrf" value="([^"]+)"`)
var backupTokenField = regexp.MustCompile(`name="token" value="([^"]+)"`)

func newTestConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.LoadFrom(func(key string) string {
		switch key {
		case "APP_ENV":
			return "dev"
		case "ADDR":
			return "127.0.0.1:24443"
		case "TLS_MODE":
			return "false"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	cfg.SetAppDir(t.TempDir())
	return cfg
}

func request(h http.Handler, method, path string, body io.Reader, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func loginAndChangePassword(t *testing.T, h http.Handler, db *sql.DB, initialPassword string) (*http.Cookie, string) {
	t.Helper()
	getRec := request(h, http.MethodGet, "/login", nil, nil, "")
	body := getRec.Body.String()
	match := csrfField.FindSubmatch([]byte(body))
	if len(match) != 2 {
		t.Fatalf("login csrf missing: %s", body)
	}
	var loginCookie *http.Cookie
	for _, c := range getRec.Result().Cookies() {
		if strings.Contains(c.Name, "login_csrf") {
			loginCookie = c
		}
	}
	if loginCookie == nil {
		t.Fatal("login csrf cookie missing")
	}
	form := url.Values{"username": {"admin"}, "password": {initialPassword}, "_csrf": {string(match[1])}}
	postRec := request(h, http.MethodPost, "/login", strings.NewReader(form.Encode()), loginCookie, "")
	if postRec.Code != http.StatusSeeOther {
		t.Fatalf("login status=%d body=%s", postRec.Code, postRec.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, c := range postRec.Result().Cookies() {
		if strings.Contains(c.Name, "session") && !strings.Contains(c.Name, "csrf") {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("session cookie missing after login")
	}
	csrf := sessionCSRF(t, db, sessionCookie.Value)

	const newPassword = "Str0ng!Pass2026"
	change := url.Values{
		"current_password":     {initialPassword},
		"new_password":         {newPassword},
		"new_password_confirm": {newPassword},
	}
	changeRec := request(h, http.MethodPost, "/account/password", strings.NewReader(change.Encode()), sessionCookie, csrf)
	if changeRec.Code != http.StatusSeeOther {
		t.Fatalf("change password status=%d body=%s", changeRec.Code, changeRec.Body.String())
	}
	for _, c := range changeRec.Result().Cookies() {
		if strings.Contains(c.Name, "session") && !strings.Contains(c.Name, "csrf") {
			sessionCookie = c
		}
	}
	return sessionCookie, sessionCSRF(t, db, sessionCookie.Value)
}

func sessionCSRF(t *testing.T, db *sql.DB, token string) string {
	t.Helper()
	var csrf string
	if err := db.QueryRow(`SELECT csrf_token FROM sessions WHERE token_hash = ?`, security.SHA256Hex(token)).Scan(&csrf); err != nil {
		t.Fatalf("lookup session csrf: %v", err)
	}
	return csrf
}

func TestExternalConsumerUsesBasePlatform(t *testing.T) {
	cfg := newTestConfig(t)
	rt, err := baseapp.Open(cfg, baseapp.Options{
		AppID: "externalapp", DisplayName: "External App", Modules: Modules(),
	})
	if err != nil {
		t.Fatalf("baseapp.Open: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	if !rt.Bootstrapped() || rt.InitialAdminPassword() == "" {
		t.Fatal("expected first-run bootstrap password")
	}
	h := rt.Handler()
	db := rt.DB()

	// 未登录业务路由受统一鉴权链保护，并带有 Base 安全响应头。
	unauth := request(h, http.MethodGet, "/admin/devices", nil, nil, "")
	if unauth.Code != http.StatusSeeOther || unauth.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated /admin/devices = %d %q", unauth.Code, unauth.Header().Get("Location"))
	}
	loginPage := request(h, http.MethodGet, "/login", nil, nil, "")
	if loginPage.Header().Get("X-Content-Type-Options") != "nosniff" ||
		loginPage.Header().Get("X-Frame-Options") != "DENY" ||
		loginPage.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("security headers missing: %v", loginPage.Header())
	}

	cookie, csrf := loginAndChangePassword(t, h, db, rt.InitialAdminPassword())

	// Base 核心页面自动挂载。
	for path, needle := range map[string]string{
		"/admin/users":    "用户管理",
		"/admin/roles":    "设备管理",
		"/admin/audit":    "审计日志",
		"/admin/settings": "设备同步超时",
		"/admin/backups":  "备份",
		"/admin/tasks":    "任务中心",
	} {
		rec := request(h, http.MethodGet, path, nil, cookie, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d body=%s", path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), needle) {
			t.Fatalf("GET %s missing %q", path, needle)
		}
	}

	// 业务路由使用 Base 公共 Shell、菜单、标准列表组件和权限。
	rec := request(h, http.MethodGet, "/admin/devices", nil, cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /admin/devices = %d body=%s", rec.Code, rec.Body.String())
	}
	devicesHTML := rec.Body.String()
	for _, want := range []string{
		"设备管理", "externalapp.device_sync_timeout",
		`data-ui-external-devices-page`, `data-ui-list-toolbar`, `data-ui-list-search="devices-table"`,
		`id="devices-table"`, `ui-list-footer`, `ui-pagination`,
	} {
		if !strings.Contains(devicesHTML, want) {
			t.Fatalf("business list page missing %q", want)
		}
	}

	// 业务表单页使用公共 Card/FormLayout/FormSection/FormField/FormFooter。
	syncPage := request(h, http.MethodGet, "/admin/devices/sync", nil, cookie, "")
	if syncPage.Code != http.StatusOK {
		t.Fatalf("GET /admin/devices/sync = %d body=%s", syncPage.Code, syncPage.Body.String())
	}
	syncHTML := syncPage.Body.String()
	for _, want := range []string{
		`data-ui-external-device-form-page`, `id="device-sync-form"`, `action="/admin/devices/sync"`,
		`class="ui-form-section"`, `ui-field`, `class="ui-form-footer"`, `form="device-sync-form"`,
	} {
		if !strings.Contains(syncHTML, want) {
			t.Fatalf("business form page missing %q", want)
		}
	}

	// 注册的设置项由 Base 设置系统初始化、读取并可通过 Base 设置页保存。
	if got := rt.Settings().Get("externalapp.device_sync_timeout"); got != "30" {
		t.Fatalf("business setting = %q, want 30", got)
	}
	settingsForm := url.Values{"_csrf": {csrf}, "externalapp.device_sync_timeout": {"45"}}
	saveSettings := request(h, http.MethodPost, "/admin/settings", strings.NewReader(settingsForm.Encode()), cookie, csrf)
	if saveSettings.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/settings = %d body=%s", saveSettings.Code, saveSettings.Body.String())
	}
	if got := rt.Settings().Get("externalapp.device_sync_timeout"); got != "45" {
		t.Fatalf("updated business setting = %q, want 45", got)
	}
	settingsPage := request(h, http.MethodGet, "/admin/settings", nil, cookie, "")
	if !strings.Contains(settingsPage.Body.String(), `value="45"`) {
		t.Fatal("settings page does not render saved business setting value")
	}

	// 业务迁移拥有独立版本表，未触碰 Base 核心迁移表。
	var versionTable int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='goose_externalapp_db_version'`).Scan(&versionTable); err != nil {
		t.Fatal(err)
	}
	if versionTable != 1 {
		t.Fatalf("goose_externalapp_db_version missing")
	}

	// 缺少 CSRF 令牌的业务写请求必须被 Base 安全中间件拒绝。
	noCSRF := request(h, http.MethodPost, "/admin/devices/sync", strings.NewReader(""), cookie, "")
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST /admin/devices/sync without CSRF = %d, want 403", noCSRF.Code)
	}

	// 提交业务任务并进入 Base 任务中心。
	syncRec := request(h, http.MethodPost, "/admin/devices/sync", strings.NewReader("_csrf="+url.QueryEscape(csrf)), cookie, csrf)
	if syncRec.Code != http.StatusSeeOther || syncRec.Header().Get("Location") != "/admin/tasks" {
		t.Fatalf("POST /admin/devices/sync = %d %q body=%s", syncRec.Code, syncRec.Header().Get("Location"), syncRec.Body.String())
	}
	var taskID string
	if err := db.QueryRow(`SELECT id FROM task_center_tasks WHERE module='externalapp' ORDER BY created_at DESC LIMIT 1`).Scan(&taskID); err != nil {
		t.Fatalf("task row missing: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var snap taskcenter.Snapshot
	for {
		snap, err = rt.Tasks().Get(context.Background(), taskID, 1)
		if err == nil && snap.Status == taskcenter.StatusSucceeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task did not succeed: %+v err=%v", snap, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var devices int
	if err := db.QueryRow(`SELECT COUNT(*) FROM external_devices`).Scan(&devices); err != nil || devices != 1 {
		t.Fatalf("external_devices count=%d err=%v", devices, err)
	}
	tasksPage := request(h, http.MethodGet, "/admin/tasks", nil, cookie, "")
	if !strings.Contains(tasksPage.Body.String(), "同步外部设备") {
		t.Fatalf("task center does not show business task")
	}

	// 业务审计可写入扩展 detail 字段，并进入 Base 审计页面。
	var detail string
	if err := db.QueryRow(`SELECT detail FROM audit_logs WHERE module='externalapp' AND action='sync' ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatalf("business audit missing: %v", err)
	}
	if !strings.Contains(detail, `"device_id":"demo-1"`) || !strings.Contains(detail, `"job_name"`) {
		t.Fatalf("audit detail missing custom keys: %s", detail)
	}
	auditPage := request(h, http.MethodGet, "/admin/audit", nil, cookie, "")
	if auditPage.Code != http.StatusOK || !strings.Contains(auditPage.Body.String(), "externalapp") {
		t.Fatalf("audit page missing business event (status %d)", auditPage.Code)
	}

	// Base 系统备份由 baseapp 自动装配，业务项目不复制页面或后台任务实现。
	backupPage := request(h, http.MethodGet, "/admin/backups", nil, cookie, "")
	tokenMatch := backupTokenField.FindSubmatch(backupPage.Body.Bytes())
	if len(tokenMatch) != 2 {
		t.Fatalf("backup page missing form token: %s", backupPage.Body.String())
	}
	backupForm := url.Values{"_csrf": {csrf}, "token": {string(tokenMatch[1])}}
	backupRec := request(h, http.MethodPost, "/admin/backups", strings.NewReader(backupForm.Encode()), cookie, csrf)
	if backupRec.Code != http.StatusSeeOther {
		t.Fatalf("POST /admin/backups = %d body=%s", backupRec.Code, backupRec.Body.String())
	}
	backupLoc := backupRec.Header().Get("Location")
	if !strings.HasPrefix(backupLoc, "/admin/backups?job=") {
		t.Fatalf("POST /admin/backups redirect = %q", backupLoc)
	}
	backupJobID := strings.TrimPrefix(backupLoc, "/admin/backups?job=")
	if unescaped, err := url.QueryUnescape(backupJobID); err == nil {
		backupJobID = unescaped
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		snap, err = rt.Tasks().Get(context.Background(), backupJobID, 1)
		if err == nil && snap.Status == taskcenter.StatusSucceeded {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backup task did not succeed: %+v err=%v", snap, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	zips, err := filepath.Glob(filepath.Join(cfg.AppDir, "data", "backups", "backup-*.zip"))
	if err != nil || len(zips) == 0 {
		t.Fatalf("backup archive missing: %v", err)
	}

	// 退出后旧会话立即失效。
	logoutRec := request(h, http.MethodPost, "/logout", strings.NewReader("_csrf="+url.QueryEscape(csrf)), cookie, csrf)
	if logoutRec.Code != http.StatusSeeOther || logoutRec.Header().Get("Location") != "/login" {
		t.Fatalf("POST /logout = %d %q", logoutRec.Code, logoutRec.Header().Get("Location"))
	}
	afterLogout := request(h, http.MethodGet, "/admin/devices", nil, cookie, "")
	if afterLogout.Code != http.StatusSeeOther || afterLogout.Header().Get("Location") != "/login" {
		t.Fatalf("GET /admin/devices after logout = %d %q", afterLogout.Code, afterLogout.Header().Get("Location"))
	}

	// Close 必须停止后台 worker 并释放数据库连接。
	if err := rt.Close(); err != nil {
		t.Fatalf("Runtime.Close: %v", err)
	}
	if err := db.Ping(); err == nil {
		t.Fatal("database is still open after Runtime.Close")
	}
}
