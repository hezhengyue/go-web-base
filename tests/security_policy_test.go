package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/security"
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

// 口令到期标记写库失败时必须终止登录：不能发出普通会话，也不能记成功审计。
func TestExpiredPasswordMarkFailureAbortsLogin(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	mustExec(t, db, `UPDATE users SET password_changed_at = ? WHERE username = 'admin'`,
		time.Now().Add(-100*24*time.Hour).Unix())
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `CREATE TRIGGER fail_expired_mark BEFORE UPDATE OF must_change_password ON users
		WHEN NEW.must_change_password = 1 AND OLD.must_change_password = 0
		BEGIN SELECT RAISE(FAIL, 'mark blocked'); END`)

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
		"username": {"admin"}, "password": {testPassword}, "_csrf": {string(match[1])},
	}
	post := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	post.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post.AddCookie(loginCookie)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, post)

	if postRec.Code != http.StatusInternalServerError {
		t.Fatalf("login with failed expiry mark = %d, want 500: %s", postRec.Code, postRec.Body.String())
	}
	var sessions int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM sessions WHERE user_id = (SELECT id FROM users WHERE username='admin')`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 {
		t.Fatalf("sessions created despite failed expiry mark: %d", sessions)
	}
	var successAudits int
	if err := db.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM audit_logs WHERE module='auth' AND action='password_expired' AND outcome='success'`).Scan(&successAudits); err != nil {
		t.Fatal(err)
	}
	if successAudits != 0 {
		t.Fatalf("password_expired success audit rows = %d, want 0", successAudits)
	}
}

// 1 分钟空闲超时 + 每 50 秒访问一次：续期间隔必须缩短到 30 秒，不能沿用
// 固定的 1 分钟，否则第二次访问会把一直活跃的用户误判成超时。
func TestSessionIdleOneMinuteTouchInterval(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	form := url.Values{"session_idle_minutes": {"1"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("set idle=1 = %d", rec.Code)
	}

	// 已经静默 50 秒：还没到 1 分钟，不应注销；但必须把活动时间写回，
	// 否则下一次 50 秒后就会因为库里仍是 100 秒前而误判。
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		time.Now().Add(-50*time.Second).Unix(), security.SHA256Hex(cookie.Value))
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("idle=1 rejected a user active 50s ago: %d", rec.Code)
	}
	var lastSeen int64
	if err := db.QueryRowContext(ctx,
		`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, security.SHA256Hex(cookie.Value)).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if time.Since(time.Unix(lastSeen, 0)) > 10*time.Second {
		t.Fatalf("idle=1 request did not refresh last_seen_at after 50s: %d", lastSeen)
	}
}

// 不规则访问：空闲 1 分钟，用户 20 秒时来过（未到 30 秒续期），再过 41 秒
// 才来（距库里 61 秒、距真实上次请求 41 秒）。不能拿 61 秒的旧库时间直接
// 注销，必须留出一个续期间隔的误差，同时把活动时间补写回去。
func TestSessionIdlePersistedLagDoesNotExpireActiveUser(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	form := url.Values{"session_idle_minutes": {"1"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("set idle=1 = %d", rec.Code)
	}
	hash := security.SHA256Hex(cookie.Value)
	first := time.Now().Add(-20 * time.Second).Unix()
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`, first, hash)
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("first request 20s after activity: %d", rec.Code)
	}
	var afterFirst int64
	if err := db.QueryRowContext(ctx,
		`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, hash).Scan(&afterFirst); err != nil {
		t.Fatal(err)
	}
	if afterFirst != first {
		t.Fatalf("20s request should not renew yet: got %d, want %d", afterFirst, first)
	}

	// 模拟又过了 41 秒：距真实上次请求只有 41 秒，但库里的时间已是 61 秒前。
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		time.Now().Add(-61*time.Second).Unix(), hash)
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("irregular 41s gap expired an active user: %d", rec.Code)
	}
	var afterSecond int64
	if err := db.QueryRowContext(ctx,
		`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, hash).Scan(&afterSecond); err != nil {
		t.Fatal(err)
	}
	if time.Since(time.Unix(afterSecond, 0)) > 10*time.Second {
		t.Fatalf("irregular request did not renew last_seen_at: %d", afterSecond)
	}
}

// 活动续期写库失败时，中间件必须返回 503，保留 Cookie 和会话行，不能像
// 会话失效那样清 Cookie 把用户踢回登录页。
func TestSessionTouchFailureReturns503AndKeepsCookie(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, _ := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	hash := security.SHA256Hex(cookie.Value)
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		time.Now().Add(-2*time.Minute).Unix(), hash)
	installFailSessionTouchTrigger(t, db)

	rec := request(h, http.MethodGet, "/account", nil, cookie, "", false)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("touch failure = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("touch failure cleared/changed cookie: %v", cookies)
	}
	var count int
	if err := db.QueryRowContext(context.Background(),
		`SELECT count(*) FROM sessions WHERE token_hash = ?`, hash).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("session row removed after touch failure: %d", count)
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
	// 即使关闭空闲超时，也要续期 last_seen_at；否则重新开启 30 分钟后，
	// 上面这个 2 小时前的时间戳会立刻把一直活跃的会话注销。
	var lastSeen int64
	if err := db.QueryRowContext(ctx,
		`SELECT last_seen_at FROM sessions WHERE token_hash = ?`, security.SHA256Hex(cookie.Value)).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if time.Since(time.Unix(lastSeen, 0)) > 2*time.Minute {
		t.Fatalf("idle=0 request did not refresh last_seen_at: %d", lastSeen)
	}

	// 重新开启 30 分钟：不再手动回拨 last_seen_at，直接访问就必须仍然有效。
	form = url.Values{"session_idle_minutes": {"30"}}
	if rec := request(h, http.MethodPost, "/admin/settings", strings.NewReader(form.Encode()), cookie, csrf, false); rec.Code != http.StatusSeeOther {
		t.Fatalf("enable idle = %d", rec.Code)
	}
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("re-enabling idle logged out an active session: %d", rec.Code)
	}

	// 90 秒没活动仍在阈值内，访问时应该续期而不是注销。
	before := time.Now().Add(-90 * time.Second).Unix()
	mustExec(t, db, `UPDATE sessions SET last_seen_at = ? WHERE token_hash = ?`,
		before, security.SHA256Hex(cookie.Value))
	if rec := request(h, http.MethodGet, "/account", nil, cookie, "", false); rec.Code != http.StatusOK {
		t.Fatalf("touchable session rejected: %d", rec.Code)
	}
	if err := db.QueryRowContext(ctx, `SELECT last_seen_at FROM sessions`).Scan(&lastSeen); err != nil {
		t.Fatal(err)
	}
	if lastSeen <= before {
		t.Fatalf("active session was not renewed: %d", lastSeen)
	}
}
