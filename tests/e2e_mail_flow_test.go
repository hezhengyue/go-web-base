package tests

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/jobs"
	"github.com/your-org/go-web-base/internal/platform/security"
)

// TestMailEndToEnd 走通「测试发信 → CSV 导入 → 进度 → 导出 → 初始密码登录 →
// 强制改密 → 新密码再登录 → 审计」整条业务闭环。SMTP 用 mailtest 兜底，
// 因为真实邮箱收件这一步已经由操作者在设置页手工验证过。
func TestMailEndToEnd(t *testing.T) {
	db, cfg, srv, h := importEnv(t)
	adminC, adminCSRF := makeSession(t, db, cfg, "admin")

	// 1) 测试发信：用已保存的 SMTP 配置投递到指定收件人。
	rec := request(h, http.MethodPost, "/admin/settings/mail/test",
		strings.NewReader(url.Values{"to": {"ops@example.com"}}.Encode()), adminC, adminCSRF, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("mail test = %d %s", rec.Code, rec.Body.String())
	}

	// 2) CSV 导入：创建 e2e 账号并发送初始密码。
	rec = postImportCSV(t, h, adminC, adminCSRF, "username,display_name,email\r\ne2e,端到端,e2e@example.com\r\n")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import POST = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, adminC, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("import status = %s, want succeeded", snap.Status)
	}

	// 3) 导出：新账号应出现在用户 CSV 里。
	rec = request(h, http.MethodGet, "/admin/users/export", nil, adminC, "", false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "e2e@example.com") {
		t.Fatalf("export = %d, missing e2e user: %s", rec.Code, rec.Body.String())
	}

	// 4) 从投递的开通邮件里解出初始密码。
	password := invitePasswordFor(t, srv, "e2e@example.com")
	if password == "" {
		t.Fatal("could not extract initial password from invite mail")
	}

	// 5) 用初始密码登录：应成功，并跳到 /account（强制改密前不能进后台）。
	loginRec := postLogin(t, h, "e2e", password, "test-agent")
	if loginRec.Code != http.StatusSeeOther || loginRec.Header().Get("Location") != "/account" {
		t.Fatalf("initial login = %d %q %s", loginRec.Code, loginRec.Header().Get("Location"), loginRec.Body.String())
	}
	userCookie := sessionCookieFrom(loginRec)
	if userCookie == nil {
		t.Fatal("login did not set a session cookie")
	}

	// 强制改密在中间件层生效：未改密时访问后台应被踢回 /account。
	blocked := request(h, http.MethodGet, "/admin/users", nil, userCookie, "", false)
	if blocked.Code != http.StatusSeeOther || blocked.Header().Get("Location") != "/account" {
		t.Fatalf("must-change gate = %d %q, want redirect to /account", blocked.Code, blocked.Header().Get("Location"))
	}

	// 6) 强制改密：从 /account 页面取 CSRF，用初始密码换新密码。
	accountRec := request(h, http.MethodGet, "/account", nil, userCookie, "", false)
	if accountRec.Code != http.StatusOK {
		t.Fatalf("GET /account = %d", accountRec.Code)
	}
	accountCSRF := csrfFromHTML(accountRec.Body.String())
	if accountCSRF == "" {
		t.Fatal("account page has no CSRF token")
	}
	newPassword := "New-Strong-Password-456"
	changeRec := request(h, http.MethodPost, "/account/password",
		strings.NewReader(url.Values{
			"current_password":     {password},
			"new_password":         {newPassword},
			"new_password_confirm": {newPassword},
		}.Encode()), userCookie, accountCSRF, false)
	if changeRec.Code != http.StatusSeeOther {
		t.Fatalf("change password = %d %s", changeRec.Code, changeRec.Body.String())
	}

	// 7) 库里的 must_change_password 清 0，新密码哈希对得上。
	var mustChange int
	var hash string
	if err := db.QueryRow(`SELECT must_change_password, password_hash FROM users WHERE username = 'e2e'`).Scan(&mustChange, &hash); err != nil {
		t.Fatal(err)
	}
	if mustChange != 0 {
		t.Fatalf("must_change_password = %d, want 0 after change", mustChange)
	}
	if !security.VerifyPassword(hash, newPassword) {
		t.Fatal("new password does not match stored hash")
	}

	// 8) 用新密码重新登录，验证改密后的密码真实可用。
	relogin := postLogin(t, h, "e2e", newPassword, "test-agent")
	if relogin.Code != http.StatusSeeOther || relogin.Header().Get("Location") != "/account" {
		t.Fatalf("relogin = %d %q %s", relogin.Code, relogin.Header().Get("Location"), relogin.Body.String())
	}

	// 9) 审计闭环：登录、改密、建号、导出各留痕。
	for _, q := range []struct{ where, want string }{
		{`module = 'auth' AND action = 'login' AND outcome = 'success'`, ">=2"},
		{`module = 'auth' AND action = 'change_password' AND outcome = 'success'`, "1"},
		{`module = 'users' AND action = 'create' AND outcome = 'success'`, "1"},
		{`module = 'users' AND action = 'export' AND outcome = 'success'`, "1"},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE ` + q.where).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if q.want == ">=2" {
			if n < 2 {
				t.Fatalf("%s => %d, want >=2", q.where, n)
			}
		} else if n != 1 {
			t.Fatalf("%s => %d, want 1", q.where, n)
		}
	}
}

// sessionCookieFrom 从登录响应里挑出会话 Cookie（登录 CSRF Cookie 已被置空）。
func sessionCookieFrom(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Value != "" && !strings.Contains(c.Name, "login") {
			return c
		}
	}
	return nil
}

// csrfFromHTML 从页面里取第一个 _csrf 隐藏字段的值。
func csrfFromHTML(html string) string {
	const needle = `name="_csrf" value="`
	i := strings.Index(html, needle)
	if i < 0 {
		return ""
	}
	rest := html[i+len(needle):]
	if end := strings.Index(rest, `"`); end >= 0 {
		return rest[:end]
	}
	return ""
}

// invitePasswordFor 在假 SMTP 的收件里找到发给指定地址的开通邮件并解出密码。
func invitePasswordFor(t *testing.T, srv interface {
	Messages() []string
}, recipient string) string {
	t.Helper()
	for _, raw := range srv.Messages() {
		if strings.Contains(raw, recipient) {
			return initialPasswordFromMail(t, raw)
		}
	}
	t.Fatalf("no invite mail for %q", recipient)
	return ""
}
