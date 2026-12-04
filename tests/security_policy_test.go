package tests

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"goweb/internal/platform/security"
)

// TestPasswordPolicyFromSettings 验证「口令复杂度」改在设置页后，建号校验
// 立刻按新规则执行，不需要重启进程。
func TestPasswordPolicyFromSettings(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { security.SetPasswordPolicy(security.DefaultPasswordPolicy()) })

	// 收紧到 16 位，并勾选四类字符（勾选 = 该类必须出现）。
	form := url.Values{
		"password_min_length": {"16"},
		"password_classes":    {"upper", "lower", "digit", "symbol"},
	}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("save policy = %d %s", rec.Code, rec.Body.String())
	}

	// 14 位、四类齐全的密码：长度不够，必须被拒。
	short := url.Values{
		"username": {"policy1"}, "display_name": {"策略用户"},
		"password": {"Abcdefgh1234!"}, "role_id": {""},
	}
	rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(short.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("short password = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "至少需要 16 位") {
		t.Fatalf("error message does not follow policy: %s", rec.Body.String())
	}

	// 16 位但缺大写和符号：类别校验必须逐项报出缺哪类。
	missing := url.Values{
		"username": {"policy0"}, "display_name": {"策略用户0"},
		"password": {"abcdefgh12345678"}, "role_id": {""},
	}
	rec = request(h, http.MethodPost, "/admin/users", strings.NewReader(missing.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("password missing classes = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "密码必须包含大写字母、符号") {
		t.Fatalf("class error message = %s", rec.Body.String())
	}

	// 16 位、四类齐全：通过并跳回列表。
	good := url.Values{
		"username": {"policy2"}, "display_name": {"策略用户2"},
		"password": {"Abcdefgh12345!XY"}, "role_id": {""},
	}
	if rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(good.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("compliant password = %d, want 303: %s", rec.Code, rec.Body.String())
	}
}

// TestPasswordPolicyLoosenedAllowsShortPassword 验证放宽策略后 HashPassword
// 也跟随当前策略，而不是继续用代码里写死的 12 位三类规则（否则会 503）。
func TestPasswordPolicyLoosenedAllowsShortPassword(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { security.SetPasswordPolicy(security.DefaultPasswordPolicy()) })

	form := url.Values{"password_min_length": {"6"}, "password_classes": {"lower"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("loosen policy = %d %s", rec.Code, rec.Body.String())
	}

	short := url.Values{
		"username": {"policy-short"}, "display_name": {"短口令"},
		"password": {"abcdef"}, "role_id": {""},
	}
	if rec := request(h, http.MethodPost, "/admin/users", strings.NewReader(short.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("short password under loosened policy = %d, want 303: %s", rec.Code, rec.Body.String())
	}
}

// TestChangePasswordUsesDynamicSessionTTL 验证自助改密签发的新会话沿用
// 设置页的「会话总时限」，而不是代码里写死的 12 小时。
func TestChangePasswordUsesDynamicSessionTTL(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	form := url.Values{"session_total_hours": {"1"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("set session ttl = %d %s", rec.Code, rec.Body.String())
	}

	const newPassword = "Changed-Password-456!"
	body := url.Values{
		"current_password":     {testPassword},
		"new_password":         {newPassword},
		"new_password_confirm": {newPassword},
	}
	rec := request(h, http.MethodPost, "/account/password", strings.NewReader(body.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("change password = %d %s", rec.Code, rec.Body.String())
	}

	var issued *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookie.Name {
			issued = c
			break
		}
	}
	if issued == nil {
		t.Fatal("change password did not issue a new session cookie")
	}
	var expiresAt int64
	if err := db.QueryRowContext(context.Background(),
		`SELECT expires_at FROM sessions WHERE token_hash = ?`, security.SHA256Hex(issued.Value)).Scan(&expiresAt); err != nil {
		t.Fatal(err)
	}
	want := time.Now().Add(time.Hour).Unix()
	if diff := expiresAt - want; diff < -300 || diff > 300 {
		t.Fatalf("session expires_at = %d, want about now+1h (%d)", expiresAt, want)
	}
}

// TestPasswordClassesRequireAtLeastOne 验证四个复选框全部取消时保存被拒：
// 页面用空隐藏字段提交，handler 拼成空串，Update 必须报「至少勾选一类」。
func TestPasswordClassesRequireAtLeastOne(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"password_classes": {""}}
	rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty class selection = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "至少需要勾选一类字符") {
		t.Fatalf("empty class error message = %s", rec.Body.String())
	}
}

// TestPasswordPolicyHintFollowsSettings 保证表单提示不会和实际规则不一致。
func TestPasswordPolicyHintFollowsSettings(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { security.SetPasswordPolicy(security.DefaultPasswordPolicy()) })

	form := url.Values{"password_min_length": {"16"}, "password_classes": {"upper", "lower", "digit", "symbol"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("save policy = %d", rec.Code)
	}
	page := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("account = %d", page.Code)
	}
	if !strings.Contains(page.Body.String(), "至少 16 位") {
		t.Fatalf("account page hint is stale: %s", page.Body.String())
	}
	if !strings.Contains(page.Body.String(), "必须包含大写字母、小写字母、数字、符号") {
		t.Fatalf("account page class hint is stale")
	}
}

// TestExpiredPasswordForcesChange 验证口令到期：登录照常通过，但会话被标成
// 「必须先改密」，除个人中心外的页面都会被挡回 /account，并留下安全审计。
func TestExpiredPasswordForcesChange(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// 100 天前改的密码，默认有效期 90 天 → 已过期。
	old := time.Now().Add(-100 * 24 * time.Hour).Unix()
	mustExec(t, db, `UPDATE users SET password_changed_at = ? WHERE username = 'admin'`, old)

	cookie, _ := login(t, h, db, "admin", testPassword)

	admin := request(h, http.MethodGet, "/admin/users", nil, cookie, "", false)
	if admin.Code != http.StatusSeeOther || admin.Header().Get("Location") != "/account" {
		t.Fatalf("expired session reached admin area: %d %q", admin.Code, admin.Header().Get("Location"))
	}
	account := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if account.Code != http.StatusOK {
		t.Fatalf("account should stay reachable: %d", account.Code)
	}

	var mustChange int64
	if err := db.QueryRowContext(ctx,
		`SELECT must_change_password FROM users WHERE username = 'admin'`).Scan(&mustChange); err != nil {
		t.Fatal(err)
	}
	if mustChange != 1 {
		t.Fatalf("must_change_password = %d, want 1", mustChange)
	}

	var auditCount int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_logs WHERE module = 'auth' AND action = 'password_expired'`).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("password_expired audit rows = %d, want 1", auditCount)
	}
}

// TestPasswordExpiryDisabledKeepsSession 验证有效期设为 0 时不做任何判定。
func TestPasswordExpiryDisabledKeepsSession(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"password_valid_days": {"0"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("disable validity = %d", rec.Code)
	}
	mustExec(t, db, `UPDATE users SET password_changed_at = ? WHERE username = 'admin'`,
		time.Now().Add(-1000*24*time.Hour).Unix())

	// 重新登录：不应被标记为必须改密。
	newCookie, _ := login(t, h, db, "admin", testPassword)
	if rec := request(h, http.MethodGet, "/admin/users", nil, newCookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("validity=0 still blocked the admin area: %d", rec.Code)
	}
	var mustChange int64
	if err := db.QueryRowContext(context.Background(),
		`SELECT must_change_password FROM users WHERE username = 'admin'`).Scan(&mustChange); err != nil {
		t.Fatal(err)
	}
	if mustChange != 0 {
		t.Fatalf("must_change_password = %d, want 0", mustChange)
	}
}

// TestSessionIdleTimeoutLogsOut 验证无操作超时会注销会话并删掉会话行。
func TestSessionIdleTimeoutLogsOut(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 默认 30 分钟；把上次活动时间拨到 2 小时前。
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		time.Now().Add(-2*time.Hour).Unix(), security.SHA256Hex(cookie.Value))

	rec := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("idle session still usable: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("idle session row survived: %d", rows)
	}
}

// TestSessionIdleDisabledAndTouch 验证：设为 0 不启用；启用时活动会续期。
func TestSessionIdleDisabledAndTouch(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 关掉空闲超时：2 小时没有活动也仍然可用。
	form := url.Values{"session_idle_minutes": {"0"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("disable idle = %d", rec.Code)
	}
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		time.Now().Add(-2*time.Hour).Unix(), security.SHA256Hex(cookie.Value))
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("idle=0 still logged out: %d", rec.Code)
	}

	// 重新开启 30 分钟：90 秒没活动的会话应被续期而不是注销。
	form = url.Values{"session_idle_minutes": {"30"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable idle = %d", rec.Code)
	}
	before := time.Now().Add(-90 * time.Second).Unix()
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		before, security.SHA256Hex(cookie.Value))
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("touchable session rejected: %d", rec.Code)
	}
	var lastSeen int64
	if err := db.QueryRowContext(ctx, `SELECT last_seen_at FROM sessions`).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastSeen <= before {
		t.Fatalf("active session was not renewed: %d", lastSeen)
	}
}
