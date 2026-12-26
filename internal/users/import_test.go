package users

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/csvx"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/mail"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/worker"
	"github.com/hezhengyue/go-web-base/webui/components"
)

func renderImportJobForTest(t *testing.T, id string, snap components.TaskSnapshot, canCancel bool) string {
	t.Helper()
	var buf bytes.Buffer
	if err := ImportJob("csrf-token", id, "", snap, canCancel).Render(context.Background(), &buf); err != nil {
		t.Fatalf("render ImportJob: %v", err)
	}
	return buf.String()
}

func TestImportJobRendersSharedProgressFooterAndCancelPermission(t *testing.T) {
	running := components.TaskSnapshot{
		Status: "running", Total: 5, Done: 2, Message: "正在创建账号 2 / 5",
	}
	body := renderImportJobForTest(t, "job-1", running, true)
	for _, want := range []string{
		`class="page-mid"`, `class="ui-task-progress"`, `data-task-progress="1"`,
		`data-task-status`, `进行中`, `2 / 5`, `40%`, `正在创建账号 2 / 5`,
		`data-task-cancel`, `/admin/tasks/job-1/cancel?next=`,
		`class="ui-form-footer"`, `href="/admin/users/import"`, `>再导入一个文件</a>`,
		`href="/admin/users"`, `返回用户列表`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("running ImportJob missing %q: %s", want, body)
		}
	}
	if strings.Contains(body, `class="narrow-lg"`) {
		t.Error("ImportJob should use .page-mid, not legacy .narrow-lg")
	}

	noCancel := renderImportJobForTest(t, "job-1", running, false)
	if strings.Contains(noCancel, "data-task-cancel") || strings.Contains(noCancel, "/admin/tasks/job-1/cancel") {
		t.Error("ImportJob without tasks:write permission must not render cancel form")
	}

	done := components.TaskSnapshot{
		Status: "succeeded", Total: 1, Done: 1, Stats: []components.TaskStat{{Key: "created", Label: "已开通", Value: 1}},
	}
	completed := renderImportJobForTest(t, "job-done", done, true)
	for _, want := range []string{"已完成", "1 / 1", "100%", `data-confirm-tone="danger" hidden>`} {
		if !strings.Contains(completed, want) {
			t.Errorf("completed ImportJob missing %q: %s", want, completed)
		}
	}
}

func TestParseImportCSVUsernameCaseSensitive(t *testing.T) {
	parsed, err := parseImportCSV(strings.NewReader(
		"username,display_name,email\r\nAlice,甲,alice@example.com\r\nalice,乙,alice2@example.com\r\n",
	), csvx.UTF8, ',')
	if err != nil {
		t.Fatal(err)
	}
	rows := parsed.rows
	if len(rows) != 2 || rows[0].username != "Alice" || rows[1].username != "alice" {
		t.Fatalf("rows = %+v, want case-sensitive usernames kept distinct", rows)
	}
}

func TestParseImportCSVRequiresEmail(t *testing.T) {
	_, err := parseImportCSV(strings.NewReader(
		"username,display_name,email\r\nzhangsan,张三,\r\n",
	), csvx.UTF8, ',')
	if err == nil || !strings.Contains(err.Error(), "邮箱不能为空") {
		t.Fatalf("err = %v, want empty-email rejection", err)
	}
}

func TestParseImportCSVRejectsDuplicateEmailCaseInsensitive(t *testing.T) {
	_, err := parseImportCSV(strings.NewReader(
		"username,display_name,email\r\na,甲,dup@example.com\r\nb,乙,DUP@example.com\r\n",
	), csvx.UTF8, ',')
	if err == nil || !strings.Contains(err.Error(), "邮箱") || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("err = %v, want duplicate-email rejection", err)
	}
}

// 只有表头是合法的空导入：解析返回空切片而不是错误，交由调用方登记 total=0。
func TestParseImportCSVHeaderOnly(t *testing.T) {
	parsed, err := parseImportCSV(strings.NewReader("username,display_name,email\r\n"), csvx.UTF8, ',')
	if err != nil {
		t.Fatalf("header-only CSV = %v, want empty rows without error", err)
	}
	if len(parsed.rows) != 0 {
		t.Fatalf("rows = %d, want 0", len(parsed.rows))
	}
}

// 中文表头是正式口径，英文别名只为兼容旧文件。两种都写一遍属于同一个字段
// 映射两次，必须拒绝——否则"以哪一列为准"就成了隐式规则。
func TestParseImportCSVChineseHeadersAndAliases(t *testing.T) {
	parsed, err := parseImportCSV(strings.NewReader(
		"邮箱,用户名,显示名,角色\r\nzhangsan@example.com,zhangsan,张三,\r\n",
	), csvx.UTF8, ',')
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.rows[0]; got.username != "zhangsan" || got.email != "zhangsan@example.com" || got.display != "张三" {
		t.Fatalf("row = %+v, want values mapped by 中文表头 and column order ignored", got)
	}
	if parsed.used != 4 || parsed.ignoredExport != 0 || parsed.unknown != 0 {
		t.Fatalf("parsed = %+v, want 4 used columns", parsed)
	}

	if _, err := parseImportCSV(strings.NewReader(
		"用户名,username,邮箱\r\nzhangsan,zhangsan,zhangsan@example.com\r\n",
	), csvx.UTF8, ','); err == nil || !strings.Contains(err.Error(), "出现了两次") {
		t.Fatalf("err = %v, want duplicate-field rejection", err)
	}
}

// 导出文件可以原样上传：ID、状态、创建时间都是只导出列，忽略但不报错；
// 未知列同理。计数要准确，进度页据此提示管理员。
func TestParseImportCSVIgnoresExportOnlyAndUnknownColumns(t *testing.T) {
	parsed, err := parseImportCSV(strings.NewReader(
		"ID,用户名,显示名,邮箱,角色,状态,创建时间,备注\r\n1,zhangsan,张三,zhangsan@example.com,运营,启用中,2026-12-05 10:00:00,测试\r\n",
	), csvx.UTF8, ',')
	if err != nil {
		t.Fatal(err)
	}
	if parsed.used != 4 || parsed.ignoredExport != 3 || parsed.unknown != 1 {
		t.Fatalf("parsed = %+v, want used=4 ignored=3 unknown=1", parsed)
	}
}

// 显示名不是必需列：留空时用用户名顶上，避免建出"列表里没有名字"的账号。
func TestParseImportCSVDisplayNameFallsBackToUsername(t *testing.T) {
	parsed, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱\r\nzhangsan,zhangsan@example.com\r\n",
	), csvx.UTF8, ',')
	if err != nil {
		t.Fatal(err)
	}
	if parsed.rows[0].display != "zhangsan" {
		t.Fatalf("display = %q, want username fallback", parsed.rows[0].display)
	}
}

// 缺少必需列时的报错必须点名缺哪一列，而不是让管理员去猜。
func TestParseImportCSVMissingRequiredColumn(t *testing.T) {
	_, err := parseImportCSV(strings.NewReader("用户名\r\nzhangsan\r\n"), csvx.UTF8, ',')
	if err == nil || !strings.Contains(err.Error(), "缺少必需列：邮箱") {
		t.Fatalf("err = %v, want missing-email-column rejection", err)
	}
}

// 「文件编码」参数只有空串/auto 表示自动识别；合法编码按选择走；其它值
// 必须明确报错，不能悄悄降级成自动识别。
func TestImportEncodingChoice(t *testing.T) {
	cases := []struct {
		in   string
		want csvx.Encoding
		bad  bool
	}{
		{"", "", false},
		{"auto", "", false},
		{" AUTO ", "", false},
		{"utf-8", csvx.UTF8, false},
		{"UTF8", csvx.UTF8, false},
		{"gbk", csvx.GBK, false},
		{"utf-16le", csvx.UTF16LE, false},
		{"utf-16be", csvx.UTF16BE, false},
		{"invalid", "", true},
		{"gb18030", "", true},
	}
	for _, tc := range cases {
		got, err := importEncodingChoice(tc.in)
		if tc.bad {
			if err == nil {
				t.Fatalf("importEncodingChoice(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("importEncodingChoice(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

// 上传页的"需要的列"说明必须覆盖每一个导入字段，且表头与 schema 一致：
// 说明文字直接取 Field.Description，不再有第二张文案表。
func TestImportColumnHintsCoverSchema(t *testing.T) {
	hints := importColumnHints()
	fields := userSchema.ImportFields()
	if len(hints) != len(fields) {
		t.Fatalf("hints = %d, import fields = %d", len(hints), len(fields))
	}
	seen := map[string]bool{}
	for i, f := range fields {
		if hints[i].Header != f.Header {
			t.Fatalf("hint %d header = %q, want %q", i, hints[i].Header, f.Header)
		}
		if f.Description == "" {
			t.Fatalf("field %q has no Description in schema", f.Key)
		}
		if hints[i].Note != f.Description {
			t.Fatalf("hint %d note = %q, want schema Description %q", i, hints[i].Note, f.Description)
		}
		if seen[hints[i].Header] {
			t.Fatalf("duplicate hint header %q", hints[i].Header)
		}
		seen[hints[i].Header] = true
	}
}

// 中间出现空表头说明那一列的数据没人认领，必须拒绝；末尾的空表头列（可多个）
// 是 Excel 导出的常见现象，允许忽略。
func TestParseImportCSVEmptyHeaderPositions(t *testing.T) {
	if _, err := parseImportCSV(strings.NewReader(
		"用户名,,邮箱\r\nzhangsan,x,zhangsan@example.com\r\n",
	), csvx.UTF8, ','); err == nil || !strings.Contains(err.Error(), "第 2 列为空") {
		t.Fatalf("err = %v, want middle-empty-header rejection", err)
	}
	parsed, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱,\r\nzhangsan,zhangsan@example.com,\r\n",
	), csvx.UTF8, ',')
	if err != nil {
		t.Fatalf("trailing empty header = %v, want accepted", err)
	}
	if len(parsed.rows) != 1 || parsed.rows[0].email != "zhangsan@example.com" {
		t.Fatalf("rows = %+v", parsed.rows)
	}
	// 末尾空表头下写了数据：同样不能静默丢掉。
	if _, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱,\r\nzhangsan,zhangsan@example.com,IMPORTANT\r\n",
	), csvx.UTF8, ','); err == nil || !strings.Contains(err.Error(), "第 3 列没有表头") {
		t.Fatalf("err = %v, want empty-header-data rejection", err)
	}
}

// 用户导入保持严格引号模式：格式错误的文件要明确报错，不能被宽松解析
// 悄悄接受后建出一个名字带引号的账号。
func TestParseImportCSVRejectsUnescapedQuote(t *testing.T) {
	_, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱\r\nzhang\"san,zhangsan@example.com\r\n",
	), csvx.UTF8, ',')
	if err == nil || !strings.Contains(err.Error(), "引号") {
		t.Fatalf("err = %v, want strict-quote rejection", err)
	}
}

// 记录列数与表头不一致时不能把缺的列当空值继续导入。
func TestParseImportCSVRejectsColumnCountMismatch(t *testing.T) {
	_, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱\r\nzhangsan\r\n",
	), csvx.UTF8, ',')
	if err == nil || !strings.Contains(err.Error(), "列") {
		t.Fatalf("err = %v, want column-count rejection", err)
	}
}

// 导出的表头必须与 schema 完全一致，且导入能认出自己的导出文件。
func TestUserSchemaExportAndReimport(t *testing.T) {
	if err := userSchema.Validate(); err != nil {
		t.Fatalf("userSchema invalid: %v", err)
	}
	header := userSchema.ExportHeaders()
	want := []string{"ID", "用户名", "显示名", "邮箱", "角色", "状态", "创建时间"}
	if strings.Join(header, "|") != strings.Join(want, "|") {
		t.Fatalf("headers = %v, want %v", header, want)
	}
	m, err := userSchema.MapHeaders(header)
	if err != nil {
		t.Fatalf("MapHeaders(export headers) = %v", err)
	}
	if len(m.Recognized) != 4 || len(m.IgnoredExportOnly) != 3 {
		t.Fatalf("mapping = %+v, want 4 recognized + 3 export-only", m)
	}
}

// 没有后台 worker 生命周期时必须拒绝接单，不能降级成裸 goroutine：
// 否则服务关闭后导入还在写库，属于最难查的一类竞态。
func TestImportStartRejectsWithoutWorkers(t *testing.T) {
	db, q, log, _, mgr, _ := importTestEnv(t)
	h := &Handler{db: db, q: q, log: log, tasks: mgr} // 故意不注入 workers

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "users.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("username,display_name,email\r\nx,X,x@example.com\r\n")); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/users/import", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.importStart(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "后台任务管理器未初始化") {
		t.Fatalf("body = %q, want worker rejection", rec.Body.String())
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'x'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("import ran without a worker runner")
	}
}

type panicNotifier struct{}

func (panicNotifier) SendInvite(context.Context, Invite) error { panic("boom") }

// runImport 跑在独立 goroutine 里，必须自己 recover：panic 只让任务失败，
// 不能把整个进程带崩。发信 panic 更要紧的是账号要先回滚——只标记任务失败、
// 却留下一个收不到密码的账号，比直接失败更难收拾。
func TestRunImportRollsBackOnNotifierPanic(t *testing.T) {
	db, q, log, actor, mgr, _ := importTestEnv(t)
	h := &Handler{db: db, q: q, log: log, tasks: mgr}
	snap := runImportTask(t, mgr, actor, 1, func(ctx context.Context, handle *taskcenter.Handle) error {
		return h.runImport(ctx, handle, actor, []importRow{{line: 1, username: "u-panic", display: "U", email: "u@example.com"}}, panicNotifier{})
	})
	if snap.Status != taskcenter.StatusFailed {
		t.Fatalf("status = %s, want failed", snap.Status)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'u-panic'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("panic in mail sender left an orphan account")
	}
}

// cancelNotifier 模拟"发信期间服务被停"：任务 context 先被取消，发信再失败。
type cancelNotifier struct{ cancel context.CancelFunc }

func (n cancelNotifier) SendInvite(context.Context, Invite) error {
	n.cancel()
	return errors.New("邮件服务器连接被中断")
}

// ctx 已经取消时，回滚仍然必须成功：清理用自己的 5 秒窗口，不继承取消状态。
func TestImportOneRollsBackAfterContextCancel(t *testing.T) {
	db, q, log, actor, _, _ := importTestEnv(t)
	h := &Handler{db: db, q: q, log: log}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := h.importOne(ctx, actor, importRow{
		line: 1, username: "u-cancel", display: "U", email: "u@example.com",
	}, cancelNotifier{cancel: cancel})
	if err == nil || !strings.Contains(err.Error(), "已回滚") {
		t.Fatalf("err = %v, want rollback confirmation", err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'u-cancel'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("cancelled context prevented the account rollback")
	}
}

// unknownNotifier 模拟"服务器已收下邮件，但最终确认丢失"：发信返回
// mail.ErrDeliveryUnknown，账号不能回滚。
type unknownNotifier struct{}

func (unknownNotifier) SendInvite(context.Context, Invite) error {
	return fmt.Errorf("等待邮件最终确认失败: %w", mail.ErrDeliveryUnknown)
}

// 投递结果未知时保留账号，任务标失败并单独计入"待确认"，不能混进普通失败。
func TestRunImportKeepsAccountWhenDeliveryUnknown(t *testing.T) {
	db, q, log, actor, mgr, _ := importTestEnv(t)
	h := &Handler{db: db, q: q, log: log, tasks: mgr}
	snap := runImportTask(t, mgr, actor, 1, func(ctx context.Context, handle *taskcenter.Handle) error {
		return h.runImport(ctx, handle, actor, []importRow{
			{line: 1, username: "u-unknown", display: "未知", email: "unknown@example.com"},
		}, unknownNotifier{})
	})
	if snap.Status != taskcenter.StatusFailed {
		t.Fatalf("status = %s, want failed", snap.Status)
	}
	stats := map[string]int{}
	for _, s := range snap.Stats {
		stats[s.Key] = int(s.Value)
	}
	if stats["created"] != 0 || stats["failed"] != 0 || stats["unknown"] != 1 {
		t.Fatalf("stats = %v, want created=0 failed=0 unknown=1", stats)
	}
	if len(snap.Errors) == 0 || !strings.Contains(snap.Errors[0].Message, "投递结果未知") {
		t.Fatalf("errors = %+v, want delivery-unknown hint", snap.Errors)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'u-unknown'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("delivery-unknown row was rolled back; the user may already have the password")
	}
}

// shutdownAfterSend 模拟"第一封发完、服务就被停"：发信已成功，等待任务
// context 被取消后按发送成功返回，验证已开出的账号会被记账。
type shutdownAfterSend struct {
	first chan struct{}
	once  sync.Once
}

func (n *shutdownAfterSend) SendInvite(ctx context.Context, _ Invite) error {
	n.once.Do(func() { close(n.first) })
	<-ctx.Done()
	return nil
}

// 任务被服务停止中断时，已经开出去的账号必须先记账再标中断：只写状态会让
// 管理员看不出停之前到底建了几个账号。
func TestRunImportSavesStatsWhenInterrupted(t *testing.T) {
	db, q, log, actor, mgr, workers := importTestEnv(t)
	h := &Handler{db: db, q: q, log: log, tasks: mgr}
	notifier := &shutdownAfterSend{first: make(chan struct{})}
	// 直接提交任务，等第一封邮件进入发送后再停止 worker。
	snap, _, err := mgr.Submit(context.Background(), taskcenter.StartRequest{
		Module: importModule, Type: importModule, Title: "导入用户", OwnerID: actor.ID, OwnerName: actor.Name, Total: 2,
	}, func(ctx context.Context, handle *taskcenter.Handle) error {
		return h.runImport(ctx, handle, actor, []importRow{
			{line: 1, username: "u-stop-1", display: "停一", email: "stop1@example.com"},
			{line: 2, username: "u-stop-2", display: "停二", email: "stop2@example.com"},
		}, notifier)
	})
	if err != nil {
		t.Fatal(err)
	}
	<-notifier.first
	workers.Stop()
	workers.Wait()
	final, err := mgr.Get(context.Background(), snap.ID, actor.ID)
	if err != nil {
		t.Fatal(err)
	}
	if final.Status != taskcenter.StatusInterrupted {
		t.Fatalf("status = %s, want interrupted", final.Status)
	}
	stats := map[string]int{}
	for _, s := range final.Stats {
		stats[s.Key] = int(s.Value)
	}
	if stats["created"] != 1 || stats["failed"] != 0 {
		t.Fatalf("stats = %v, want created=1 failed=0", stats)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE username LIKE 'u-stop-%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("created users = %d, want 1", n)
	}
}

// 令牌必须自己就能过自己的白名单：以前随机源失败会退回 "fallback-<时间戳>"，
// 含非十六进制字符，必被 isImportToken 拒绝。现在只返回十六进制，或者报错。
func TestNewImportTokenPassesOwnWhitelist(t *testing.T) {
	for i := 0; i < 8; i++ {
		token, err := newImportToken()
		if err != nil {
			t.Fatalf("newImportToken() = %v", err)
		}
		if !isImportToken(token) {
			t.Fatalf("newImportToken() = %q, rejected by isImportToken", token)
		}
		if len(token) != 32 || len(token) > importTokenMaxLen {
			t.Fatalf("token length = %d, want 32 and ≤ %d", len(token), importTokenMaxLen)
		}
	}
}

// importTestEnv 起一个空库、播种内置管理员，返回测试需要的依赖。
func importTestEnv(t *testing.T) (*sql.DB, *store.Queries, *slog.Logger, Actor, *taskcenter.Manager, *worker.Group) {
	t.Helper()
	cfg := usersTestConfig(t)
	db, err := database.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := database.Seed(context.Background(), db, "A-Very-Strong-Password-123", log); err != nil {
		t.Fatal(err)
	}
	q := store.New(db)
	admin, err := q.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	actor := Actor{ID: admin.ID, Name: "admin", Role: rbac.SystemAdminCode, Permissions: rbac.Codes()}
	workers := worker.NewGroup()
	t.Cleanup(func() { workers.Stop(); workers.Wait() })
	mgr, err := taskcenter.New(db, workers, taskcenter.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return db, q, log, actor, mgr, workers
}

// runImportTask 通过任务中心同步等待一次导入任务进入终态并返回快照。
func runImportTask(t *testing.T, mgr *taskcenter.Manager, actor Actor, total int, run func(context.Context, *taskcenter.Handle) error) taskcenter.Snapshot {
	t.Helper()
	snap, _, err := mgr.Submit(context.Background(), taskcenter.StartRequest{
		Module: importModule, Type: importModule, Title: "导入用户",
		OwnerID: actor.ID, OwnerName: actor.Name, Total: total,
	}, run)
	if err != nil {
		t.Fatalf("submit import task: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		got, err := mgr.Get(context.Background(), snap.ID, actor.ID)
		if err != nil {
			t.Fatalf("get import task: %v", err)
		}
		if got.Status.Terminal() {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting import task, status=%s", got.Status)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 角色名称里的逗号、分号都是合法字符，导入必须原样按名称匹配，不能把它们
// 当多角色分隔符拆开。一个用户只挂一个角色（user_roles.user_id 是主键）。
func TestRoleIDForImportKeepsPunctuationInName(t *testing.T) {
	db, q, log, actor, _, _ := importTestEnv(t)
	h := &Handler{db: db, q: q, log: log}
	for i, name := range []string{"财务,运营", "研发;测试"} {
		if _, err := db.Exec(`INSERT INTO roles (code, name, description, name_key) VALUES (?, ?, '', ?)`,
			fmt.Sprintf("role_test_%d", i), name, rbac.RoleNameKey(name)); err != nil {
			t.Fatalf("insert role %q: %v", name, err)
		}
	}
	for _, name := range []string{"财务,运营", "研发;测试"} {
		id, err := h.roleIDForImport(context.Background(), actor, name)
		if err != nil {
			t.Fatalf("roleIDForImport(%q) = %v, want the role resolved by its full name", name, err)
		}
		if id == 0 {
			t.Fatalf("roleIDForImport(%q) returned no role", name)
		}
	}
}

// 解析错误必须原样保留 csvx 的定位信息（含列号），不能退化成"某行出错"。
func TestImportReadErrorKeepsColumn(t *testing.T) {
	err := importReadError(&csvx.ParseError{Line: 2, Column: 4, Reason: "引号格式不正确"})
	want := "CSV 解析失败：第 2 行第 4 列：引号格式不正确"
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}
	if !strings.Contains(err.Error(), "第 4 列") {
		t.Fatal("column position was dropped from the error message")
	}
}

// 只有角色列有值的行不是空行：必须进入业务校验，明确提示缺少邮箱/用户名，
// 不能因为前三列为空就被静默跳过。真正的全空行仍然忽略。
func TestParseImportCSVRowWithOnlyRoleIsNotBlank(t *testing.T) {
	_, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱,角色\r\n,,运营\r\n",
	), csvx.UTF8, ',')
	if err == nil || !strings.Contains(err.Error(), "邮箱不能为空") {
		t.Fatalf("err = %v, want empty-email rejection", err)
	}

	parsed, err := parseImportCSV(strings.NewReader(
		"用户名,邮箱\r\n,\r\n",
	), csvx.UTF8, ',')
	if err != nil {
		t.Fatalf("blank row = %v, want skipped", err)
	}
	if len(parsed.rows) != 0 {
		t.Fatalf("rows = %+v, want no rows", parsed.rows)
	}
}

func usersTestConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.LoadFrom(func(k string) string {
		switch k {
		case "APP_ENV":
			return "dev"
		case "ADDR":
			return "127.0.0.1:24443"
		case "TLS_MODE":
			return "false"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.SetAppDir(t.TempDir())
	return cfg
}
