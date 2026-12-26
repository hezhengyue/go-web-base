package tests

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/jobs"
	"github.com/hezhengyue/go-web-base/platform/mail/mailtest"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

// importEnv 起一个本地假 SMTP，并把邮件配置写进 app_settings。
// 配置必须在 buildHandler 之前写：设置缓存是启动时加载的。
func importEnv(t *testing.T) (*sql.DB, config.Config, *mailtest.Server, http.Handler) {
	t.Helper()
	srv, err := mailtest.Start(mailtest.Options{})
	if err != nil {
		t.Fatalf("start fake smtp: %v", err)
	}
	t.Cleanup(srv.Close)

	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	now := time.Now().Unix()
	for k, v := range map[string]string{
		"mail_enabled":   "1",
		"smtp_host":      "127.0.0.1",
		"smtp_port":      strconv.Itoa(srv.Port()),
		"smtp_from":      "noreply@example.com",
		"smtp_from_name": "账号通知",
		"site_base_url":  "https://gw.example.com",
	} {
		mustExec(t, db, `INSERT INTO app_settings (key, value, updated_at) VALUES (?, ?, ?)`, k, v, now)
	}
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	return db, cfg, srv, h
}

func postImportCSV(t *testing.T, h http.Handler, c *http.Cookie, csrf, csv string) *httptest.ResponseRecorder {
	return postImportCSVToken(t, h, c, csrf, "", csv)
}

func postImportCSVToken(t *testing.T, h http.Handler, c *http.Cookie, csrf, token, csv string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_csrf", csrf); err != nil {
		t.Fatal(err)
	}
	if token != "" {
		if err := mw.WriteField("import_token", token); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("file", "users.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(csv)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/users/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func importTokenFromPage(t *testing.T, html string) string {
	t.Helper()
	const needle = `name="import_token" value="`
	i := strings.Index(html, needle)
	if i < 0 {
		t.Fatalf("import token not found in page")
	}
	rest := html[i+len(needle):]
	end := strings.Index(rest, `"`)
	if end < 0 {
		t.Fatal("unterminated import token")
	}
	return rest[:end]
}

func waitImport(t *testing.T, h http.Handler, c *http.Cookie, id string) jobs.Snapshot {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		rec := request(h, http.MethodGet, "/admin/users/import/state?job="+id, nil, c, "", false)
		if rec.Code != http.StatusOK {
			t.Fatalf("state = %d %s", rec.Code, rec.Body.String())
		}
		var snap jobs.Snapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("decode snapshot: %v", err)
		}
		if snap.Status != jobs.StatusRunning {
			return snap
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("import did not finish in time")
	return jobs.Snapshot{}
}

// 三行：一行成功、一行收件人被 SMTP 拒绝（必须回滚账号）、一行邮箱格式非法。
func TestUserImportSendsMailAndRollsBackFailures(t *testing.T) {
	db, cfg, srv, h := importEnv(t)
	srv.RejectRecipient("bob@example.com")

	c, csrf := makeSession(t, db, cfg, "admin")
	csv := strings.Join([]string{
		"username,display_name,email,role",
		"alice,爱丽丝,alice@example.com,",
		"bob,鲍勃,bob@example.com,",
		"carol,卡罗尔,not-an-email,",
	}, "\r\n")

	rec := postImportCSV(t, h, c, csrf, csv)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import POST = %d %s", rec.Code, rec.Body.String())
	}
	loc := rec.Header().Get("Location")
	id := strings.TrimPrefix(loc, "/admin/users/import?job=")
	if id == "" || id == loc {
		t.Fatalf("unexpected redirect: %q", loc)
	}
	snap := waitImport(t, h, c, id)
	if snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", snap.Status)
	}
	stats := map[string]int{}
	for _, s := range snap.Stats {
		stats[s.Key] = s.Value
	}
	if stats["created"] != 1 || stats["failed"] != 2 {
		t.Fatalf("stats = %+v, want created=1 failed=2", snap.Stats)
	}
	if snap.ErrorTotal < 1 || len(snap.Errors) == 0 {
		t.Fatalf("expected per-row errors, got %+v", snap.Errors)
	}

	// 成功的账号：邮箱写入、首次登录强制改密。
	var email string
	var mustChange int
	if err := db.QueryRow(`SELECT email, must_change_password FROM users WHERE username = 'alice'`).Scan(&email, &mustChange); err != nil {
		t.Fatalf("alice: %v", err)
	}
	if email != "alice@example.com" || mustChange != 1 {
		t.Fatalf("alice email=%q must_change=%d", email, mustChange)
	}
	// 发信失败的行必须回滚，不能留下收不到密码的账号。
	for _, name := range []string{"bob", "carol"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ?`, name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s was left behind after failure", name)
		}
	}

	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("smtp received %d messages, want 1", len(msgs))
	}
	if !strings.Contains(msgs[0], "alice@example.com") {
		t.Fatalf("mail went to the wrong recipient: %q", msgs[0])
	}
}

// 邮件未配置时导入入口要拦住请求，而不是建了号却发不出密码。
func TestUserImportRequiresMailConfig(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "username,display_name,email\r\nx,X,x@example.com\r\n")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "邮件服务未配置") {
		t.Fatalf("POST without mail config = %d, want 200 with hint", rec.Code)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'x'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("user created although mail was not configured")
	}

	page := request(h, http.MethodGet, "/admin/users/import", nil, c, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("GET import page = %d", page.Code)
	}
	if !strings.Contains(page.Body.String(), "disabled") {
		t.Fatal("import page should disable the submit button when mail is not configured")
	}
}

// 表头缺列时整体拒绝，避免"导进去一半才发现列不对"。报错要点名缺哪一列。
func TestUserImportRejectsBadHeader(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "name,mail\r\nx,x@example.com\r\n")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "缺少必需列：用户名、邮箱") {
		t.Fatalf("bad header = %d %s, want 200 with missing-column hint", rec.Code, rec.Body.String())
	}
}

// 邮箱是开通邮件的投递地址，导入场景下必须填，不能在解析阶段放过。
func TestUserImportRejectsEmptyEmail(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "\ufeffusername,display_name,email\r\nzhangsan,张三,\r\n")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "邮箱不能为空") {
		t.Fatalf("empty email = %d, want 200 with hint", rec.Code)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'zhangsan'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("user created although email was empty")
	}
}

// 超级管理员受 DeleteUserTx 保护，发信失败无法回滚，因此批量导入直接拒绝。
// role 列填的是角色名称，所以这里用「超级管理员」而不是内部 code。
func TestUserImportBlocksAdminRole(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "username,display_name,email,role\r\nsuper,超级,super@example.com,超级管理员\r\n")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import POST = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	snap := waitImport(t, h, c, id)
	if snap.Status != jobs.StatusFailed {
		t.Fatalf("status = %s, want failed (all rows rejected)", snap.Status)
	}
	joined := ""
	for _, e := range snap.Errors {
		joined += e.Message + "\n"
	}
	if !strings.Contains(joined, "不能分配「超级管理员」角色") {
		t.Fatalf("errors = %q, want admin-role rejection", joined)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'super'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("super admin account was created")
	}
}

// 同一张导入表单重复提交（双击/浏览器重放）只产生一个任务，不重复建号。
func TestUserImportStartOnce(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	page := request(h, http.MethodGet, "/admin/users/import", nil, c, "", false)
	token := importTokenFromPage(t, page.Body.String())
	csv := "username,display_name,email\r\nonce,一次,once@example.com\r\n"

	rec1 := postImportCSVToken(t, h, c, csrf, token, csv)
	loc1 := rec1.Header().Get("Location")
	rec2 := postImportCSVToken(t, h, c, csrf, token, csv)
	loc2 := rec2.Header().Get("Location")
	if loc1 == "" || loc1 != loc2 {
		t.Fatalf("repeated submit locations differ: %q vs %q", loc1, loc2)
	}
	id := strings.TrimPrefix(loc1, "/admin/users/import?job=")
	waitImport(t, h, c, id)

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'once'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("once users = %d, want exactly 1", n)
	}
}

// 编码与分隔符自动识别：GBK 逗号和 UTF-16LE Tab 都不需要用户选择，直接上传即可。
func TestUserImportDetectsEncoding(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		user string
		mail string
	}{
		{
			name: "gbk",
			data: gbkBytes(t, "username,display_name,email\r\ngbkuser,张三,gbk@example.com\r\n"),
			user: "gbkuser",
			mail: "gbk@example.com",
		},
		{
			name: "utf16le-tab",
			data: utf16Bytes(t, "username\tdisplay_name\temail\r\nleuser\t李四\tle@example.com\r\n"),
			user: "leuser",
			mail: "le@example.com",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, cfg, srv, h := importEnv(t)
			c, csrf := makeSession(t, db, cfg, "admin")
			rec := postImportRaw(t, h, c, csrf, tc.data)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("import POST = %d %s", rec.Code, rec.Body.String())
			}
			id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
			if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
				t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
			}
			var display string
			if err := db.QueryRow(`SELECT display_name FROM users WHERE username = ?`, tc.user).Scan(&display); err != nil {
				t.Fatalf("%s not created: %v", tc.user, err)
			}
			if display == "" || display == "张三" && tc.name != "gbk" {
				t.Fatalf("display_name = %q", display)
			}
			if msgs := srv.Messages(); len(msgs) != 1 || !strings.Contains(msgs[0], tc.mail) {
				t.Fatalf("invite mail not delivered to %s", tc.mail)
			}
		})
	}
}

// 幂等 token 直接进 StartOnce 的键，必须约束长度和字符集。
func TestUserImportRejectsBadToken(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	csv := "username,display_name,email\r\nbad,坏, bad@example.com\r\n"
	for _, token := range []string{strings.Repeat("a", 200), "token with space", "中文token"} {
		rec := postImportCSVToken(t, h, c, csrf, token, csv)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "导入令牌不合法") {
			t.Fatalf("token %q = %d, want 200 with token rejection", token, rec.Code)
		}
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'bad'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("user created despite invalid import token")
	}
}

// 示例 CSV 只说明字段格式：表头正好是导入需要的列，邮箱与角色故意留空。
// 模板不能承诺"下载即导入"——example.com 不可收信，照抄上传只会在解析阶段
// 被"邮箱不能为空"挡住，这比收不到密码的账号安全。
func TestUserImportTemplateDownload(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := request(h, http.MethodGet, "/admin/users/import/template", nil, c, "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("template = %d %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/csv") {
		t.Fatalf("content-type = %q", ct)
	}
	body := strings.TrimPrefix(rec.Body.String(), "\uFEFF")
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 2 {
		t.Fatalf("template lines = %d, want header + 1 example", len(lines))
	}
	if strings.TrimRight(lines[0], "\r") != "用户名,显示名,邮箱,角色" {
		t.Fatalf("template header = %q, want 中文表头（与 schema 一致）", lines[0])
	}
	example := strings.TrimRight(lines[1], "\r")
	if example != "zhangsan,张三,," {
		t.Fatalf("template example = %q, want empty email and role", example)
	}
	if strings.Contains(body, "operator") || strings.Contains(body, "example.com") {
		t.Fatalf("template still ships a placeholder that looks usable:\n%s", body)
	}
	page := request(h, http.MethodGet, "/admin/users/import", nil, c, "", false)
	if !strings.Contains(page.Body.String(), "/admin/users/import/template") {
		t.Fatal("import page does not link the sample CSV")
	}
	if !strings.Contains(page.Body.String(), "只说明字段格式") {
		t.Fatal("import page does not explain that the sample only shows the format")
	}

	// 原样上传示例必须被拒绝，不能建出收不到密码的账号。
	post := postImportRaw(t, h, c, csrf, []byte(body))
	if post.Code != http.StatusOK || !strings.Contains(post.Body.String(), "邮箱不能为空") {
		t.Fatalf("template import = %d %s, want empty-email rejection", post.Code, post.Body.String())
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'zhangsan'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("sample row created %d users, want 0", n)
	}
}

// 导入页的两段说明必须同属一个 .import-notes 容器：.setting-help 被
// `grid-row: 2` 固定住，两段直接并排会叠在同一个网格单元里糊成一团。
func TestUserImportPageNotesDoNotOverlap(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, _ := makeSession(t, db, cfg, "admin")
	page := request(h, http.MethodGet, "/admin/users/import", nil, c, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("import page = %d", page.Code)
	}
	body := page.Body.String()
	start := strings.Index(body, `class="import-notes"`)
	if start < 0 {
		t.Fatal("两段说明必须包在 .import-notes 里，否则会叠在一起")
	}
	block := body[start:]
	if end := strings.Index(block, "</div>"); end > 0 {
		block = block[:end]
	}
	for _, want := range []string{"列顺序可以不同", "只导出列"} {
		if !strings.Contains(block, want) {
			t.Fatalf(".import-notes 里缺少说明片段 %q", want)
		}
	}
}

// 中文表头是正式口径：导入页说明、示例模板、导出表头都用它。
// 英文别名只为兼容旧文件，两条路径必须指向同一套字段。
func TestUserImportChineseHeaders(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "用户名,显示名,邮箱,角色\r\nzhangsan,张三,zhangsan@example.com,\r\n")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("chinese header import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}
	var display, email string
	if err := db.QueryRow(`SELECT display_name, email FROM users WHERE username = 'zhangsan'`).Scan(&display, &email); err != nil {
		t.Fatalf("zhangsan not created: %v", err)
	}
	if display != "张三" || email != "zhangsan@example.com" {
		t.Fatalf("row = %q %q, want 张三 / zhangsan@example.com", display, email)
	}
}

// 重开一个已完成任务时，首屏必须直接带出状态、进度和统计值，不能等 JS
// 轮询才从 0 变成真实结果。
func TestImportJobPageRendersSnapshotValues(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "用户名,显示名,邮箱,角色\r\nzhangsan,张三,zhangsan@example.com,\r\n")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}

	page := request(h, http.MethodGet, "/admin/users/import?job="+id, nil, c, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("job page = %d", page.Code)
	}
	body := page.Body.String()
	for _, want := range []string{
		"已完成", "1 / 1", "已开通", "<strong>1</strong>",
		`class="page-mid"`, `class="ui-form-footer"`, `href="/admin/users/import"`,
		">再导入一个文件</a>", "返回用户列表",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("job page missing %q in initial render", want)
		}
	}
	if strings.Contains(body, `class="narrow-lg"`) {
		t.Fatal("job page should use .page-mid rather than legacy .narrow-lg")
	}
}

// 完整走一遍"导出 → 删掉原账号 → 原样上传"：表头同源，ID/状态/创建时间被忽略，
// 进度页要告诉管理员忽略了几列，导入结果与导出内容一致。
func TestUserImportExportedFileRoundTrip(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	now := time.Now().Unix()
	mustExec(t, db, `INSERT INTO users
		(username, display_name, password_hash, status, must_change_password, created_at, updated_at, password_changed_at, email)
		VALUES ('expuser', '导出人', 'not-a-real-hash', 'active', 0, ?, ?, ?, 'expuser@example.com')`, now, now, now)

	exp := request(h, http.MethodGet, "/admin/users/export?q=expuser", nil, c, "", false)
	if exp.Code != http.StatusOK {
		t.Fatalf("export = %d %s", exp.Code, exp.Body.String())
	}
	csv := exp.Body.String()
	for _, want := range []string{"ID", "用户名", "显示名", "邮箱", "角色", "状态", "创建时间", "expuser@example.com"} {
		if !strings.Contains(csv, want) {
			t.Fatalf("export missing %q:\n%s", want, csv)
		}
	}
	// 模拟"导出后删掉原账号，再补一条新账号"：只留这一行数据，才能重新建号。
	mustExec(t, db, `DELETE FROM users WHERE username = 'expuser'`)

	post := postImportRaw(t, h, c, csrf, []byte(csv))
	if post.Code != http.StatusSeeOther {
		t.Fatalf("reimport export = %d %s", post.Code, post.Body.String())
	}
	loc := post.Header().Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("parse location %q: %v", loc, err)
	}
	id := u.Query().Get("job")
	if got := u.Query().Get("ignored"); got != "3" {
		t.Fatalf("ignored columns = %q, want 3 (ID/状态/创建时间)", got)
	}
	if got := u.Query().Get("used"); got != "4" {
		t.Fatalf("used columns = %q, want 4", got)
	}

	page := request(h, http.MethodGet, loc, nil, c, "", false)
	if page.Code != http.StatusOK {
		t.Fatalf("progress page = %d", page.Code)
	}
	if body := page.Body.String(); !strings.Contains(body, "忽略 3 个只导出列") {
		t.Fatalf("progress page does not mention ignored columns:\n%s", body)
	}

	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}
	var display, email, status string
	if err := db.QueryRow(`SELECT display_name, email, status FROM users WHERE username = 'expuser'`).Scan(&display, &email, &status); err != nil {
		t.Fatalf("expuser not recreated: %v", err)
	}
	if display != "导出人" || email != "expuser@example.com" || status != "active" {
		t.Fatalf("row = %q %q %q, want 导出人 / expuser@example.com / active", display, email, status)
	}
}

// 只有表头、没有数据行的 CSV 是合法的空导入：登记一个 total=0 的任务并立即完成，
// 与 jobs 对 total=0 的约定一致（文档承诺过这一点）。
func TestUserImportHeaderOnly(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportCSV(t, h, c, csrf, "username,display_name,email\r\n")
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("header-only import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	snap := waitImport(t, h, c, id)
	if snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, want succeeded", snap.Status)
	}
	if snap.Total != 0 {
		t.Fatalf("total = %d, want 0", snap.Total)
	}
	for _, s := range snap.Stats {
		if s.Value != 0 {
			t.Fatalf("stats = %+v, want all zero", snap.Stats)
		}
	}
}

// 上传 Excel 工作簿时按文件头直接拦住，并告诉管理员怎么另存，而不是把二进制
// 当 CSV 解析出一堆看不懂的乱码。
func TestUserImportRejectsExcelWorkbook(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"xlsx", append([]byte{0x50, 0x4B, 0x03, 0x04}, []byte("fake-zip-body")...), "xlsx"},
		{"xls", append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, []byte("fake-cfb")...), "xls"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := postImportRaw(t, h, c, csrf, tc.data)
			if rec.Code != http.StatusOK {
				t.Fatalf("excel upload = %d, want 200 with hint", rec.Code)
			}
			if body := rec.Body.String(); !strings.Contains(body, "不支持 Excel 工作簿（"+tc.want+"）") ||
				!strings.Contains(body, "另存为") {
				t.Fatalf("hint = %q, want excel rejection", body)
			}
		})
	}
}

// 大文件按整份内容校验编码：带 UTF-8 BOM 时编码已确定，不会因为探测样本在
// 64KiB 处截断（甚至截在汉字中间）而误判，中文姓名必须正确。
func TestUserImportLargeUTF8CutMidCharacter(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	// 备注列只用来把文件撑过 64KiB，导入端不认识这一列，会被忽略。
	// 64KiB 落在"备注"重复串的中间，也就是某个"备"字或"注"字的中间。
	note := strings.Repeat("备注", 12000)
	csv := "\ufeffusername,display_name,email,note\r\nbig,张三,big@example.com," + note + "\r\n"
	if len(csv) <= 64<<10 {
		t.Fatalf("test file is only %d bytes, need > 64KiB", len(csv))
	}
	rec := postImportRaw(t, h, c, csrf, []byte(csv))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("large import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}
	var display string
	if err := db.QueryRow(`SELECT display_name FROM users WHERE username = 'big'`).Scan(&display); err != nil {
		t.Fatalf("big not created: %v", err)
	}
	if display != "张三" {
		t.Fatalf("display_name = %q, want 张三 (file was misread as GBK)", display)
	}
}

// 无 BOM、含非 ASCII，且 UTF-8 与 GBK 都能完整解释的文件不能静默导入：
// GBK「隆」= C2 A1，在 UTF-8 里是「¡」。猜错不会报错，只会把姓名写错。
func TestUserImportRejectsAmbiguousEncoding(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	data := gbkBytes(t, "username,display_name,email\r\nlonguser,隆,long@example.com\r\n")
	rec := postImportRaw(t, h, c, csrf, data)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "文件编码无法可靠判断") {
		t.Fatalf("ambiguous import = %d, want 200 with encoding hint", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `name="encoding"`) {
		t.Fatal("upload page lost the encoding selector")
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'longuser'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("account created although encoding was ambiguous")
	}
}

// 用户选择 GBK 后，同一份歧义文件按 GBK 解码，姓名必须是「隆」而不是「¡」。
func TestUserImportEncodingOverrideGBK(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	data := gbkBytes(t, "username,display_name,email\r\nlonguser,隆,long@example.com\r\n")
	rec := postImportRawEncoding(t, h, c, csrf, "gbk", data)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("gbk override import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}
	var display string
	if err := db.QueryRow(`SELECT display_name FROM users WHERE username = 'longuser'`).Scan(&display); err != nil {
		t.Fatalf("longuser not created: %v", err)
	}
	if display != "隆" {
		t.Fatalf("display_name = %q, want 隆", display)
	}
}

// 服务端不能把不认识的编码参数当成"自动识别"：那会让前端规则与后端规则
// 不一致，也可能掩盖调用方的拼写错误。
func TestUserImportRejectsUnknownEncoding(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	rec := postImportRawEncoding(t, h, c, csrf, "gb18030", []byte("username,email\r\nu,u@example.com\r\n"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "文件编码选择不合法") {
		t.Fatalf("unknown encoding = %d, want 200 with encoding error", rec.Code)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'u'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("account created although encoding parameter was invalid")
	}
}

// 损坏的 UTF-16（孤立代理项 / 奇数长度）必须在创建任务前拒绝：
// x/text 会把它替换成 U+FFFD，而「�」是合法 UTF-8，能一路通过校验入库。
func TestUserImportRejectsInvalidUTF16(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	units := []uint16{'a', ',', 'b', '\r', '\n', 0xD83D} // 末尾是孤立高代理项
	data := append([]byte{0xFF, 0xFE}, rawUTF16LE(units...)...)
	rec := postImportRaw(t, h, c, csrf, data)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "不是合法的 UTF-16") {
		t.Fatalf("invalid utf-16 = %d, want 200 with UTF-16 hint", rec.Code)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'a'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("user created from invalid UTF-16 file")
	}
}

// 前 64KiB 全是 ASCII、后面才出现 GBK 中文的文件，必须按 GBK 解码。
func TestUserImportGBKAfterASCIIPrefix(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	// 一行超长 ASCII 备注把文件推过 64KiB，第二行才有 GBK 中文。
	note := strings.Repeat("a", 70<<10)
	csv := "username,display_name,email,note\r\n" +
		"prefix,前缀,prefix@example.com," + note + "\r\n" +
		"gbkbig,张三,gbkbig@example.com,\r\n"
	rec := postImportRaw(t, h, c, csrf, gbkBytes(t, csv))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("gbk import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}
	var display string
	if err := db.QueryRow(`SELECT display_name FROM users WHERE username = 'gbkbig'`).Scan(&display); err != nil {
		t.Fatalf("gbkbig not created: %v", err)
	}
	if display != "张三" {
		t.Fatalf("display_name = %q, want 张三 (file was misread as UTF-8)", display)
	}
}

// 完整文件末尾少了半个汉字：这是文件损坏，不是"探测样本被截断"。
// 必须明确报错，不能默默按 GBK 解出一段乱码。
func TestUserImportRejectsTruncatedUTF8(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	// 文件末尾停在"张三"两个汉字上，再砍掉最后一个字节，让最后一个字只剩
	// 前两个字节。这不是缺换行，是真的把一个字符切断了。
	csv := []byte("username,display_name,email\r\ntrunc,张三")
	rec := postImportRaw(t, h, c, csrf, csv[:len(csv)-1])
	if rec.Code != http.StatusOK {
		t.Fatalf("truncated upload = %d, want 200 with hint", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "被截断的 UTF-8 字符") {
		t.Fatalf("hint = %q, want truncated-utf8 rejection", body)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'trunc'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("truncated file still created a user")
	}
}

// 合法的 GBK 汉字可能恰好长得像"半个 UTF-8 字符"：GBK「唷」= E0 A1。
// 文件末尾没有换行时，无法证明它是正常的 GBK 还是被截断的 UTF-8，自动识别
// 必须报歧义；手动选 GBK 后才按 GBK 导入，姓名不能变成乱码。
func TestUserImportGBKEndsWithAmbiguousTail(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	csv := "username,email,display_name\r\ngbkamb,gbkamb@example.com,唷"
	data := gbkBytes(t, csv)
	rec := postImportRaw(t, h, c, csrf, data)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "文件编码无法可靠判断") {
		t.Fatalf("ambiguous tail import = %d, want 200 with encoding hint", rec.Code)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'gbkamb'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("account created although encoding was ambiguous")
	}

	rec = postImportRawEncoding(t, h, c, csrf, "gbk", data)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("gbk ambiguous tail import = %d %s", rec.Code, rec.Body.String())
	}
	id := strings.TrimPrefix(rec.Header().Get("Location"), "/admin/users/import?job=")
	if snap := waitImport(t, h, c, id); snap.Status != jobs.StatusSucceeded {
		t.Fatalf("status = %s, errors = %+v", snap.Status, snap.Errors)
	}
	var display string
	if err := db.QueryRow(`SELECT display_name FROM users WHERE username = 'gbkamb'`).Scan(&display); err != nil {
		t.Fatalf("gbkamb not created: %v", err)
	}
	if display != "唷" {
		t.Fatalf("display_name = %q, want 唷", display)
	}
}

// UTF-8 BOM 只表示"想写成 UTF-8"，不能证明后面的字节合法。带 BOM 的坏文件
// 必须在创建任务之前被拒绝，不能留下账号、也不该产生任务记录。
func TestUserImportRejectsInvalidUTF8AfterBOM(t *testing.T) {
	db, cfg, _, h := importEnv(t)
	c, csrf := makeSession(t, db, cfg, "admin")
	data := append([]byte{0xEF, 0xBB, 0xBF}, []byte("username,display_name,email\r\nbombad,张")...)
	data = append(data, 0xFF, 0xFE, '\r', '\n')
	rec := postImportRaw(t, h, c, csrf, data)
	if rec.Code != http.StatusOK {
		t.Fatalf("bom + invalid bytes upload = %d, want 200 with hint", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "无法识别文件编码") {
		t.Fatalf("hint = %q, want encoding rejection", body)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("invalid file created a job: %s", loc)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'bombad'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("invalid UTF-8 slipped past the BOM check into the database")
	}
}

func postImportRaw(t *testing.T, h http.Handler, c *http.Cookie, csrf string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	return postImportRawEncoding(t, h, c, csrf, "", data)
}

// postImportRawEncoding 与 postImportRaw 相同，但可以带上上传页的「文件编码」
// 选择；encoding 为空表示自动识别。
func postImportRawEncoding(t *testing.T, h http.Handler, c *http.Cookie, csrf, encoding string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_csrf", csrf); err != nil {
		t.Fatal(err)
	}
	if encoding != "" {
		if err := mw.WriteField("encoding", encoding); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("file", "users.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/users/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func gbkBytes(t *testing.T, s string) []byte {
	t.Helper()
	out, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// rawUTF16LE 直接拼裸 UTF-16LE 码元，用于构造孤立代理项等坏文件。
func rawUTF16LE(units ...uint16) []byte {
	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}
	return out
}

func utf16Bytes(t *testing.T, s string) []byte {
	t.Helper()
	out, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return out
}
