package tests

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hezhengyue/go-web-base/platform/jobs"
)

var backupName = regexp.MustCompile(`backup-[0-9]{8}-[0-9]{6}(-[0-9]+)?\.zip`)

// 备份从创建到下载、删除走一遍真实路由：任务在后台完成，页面只负责轮询。
func TestBackupCreateDownloadDelete(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := makeSession(t, db, cfg, "admin")

	page := request(h, http.MethodGet, "/admin/backups", nil, cookie, "", false)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "立即备份") {
		t.Fatalf("backup page status=%d body=%s", page.Code, page.Body.String())
	}
	if strings.Contains(page.Body.String(), "在后台生成 ZIP") || strings.Contains(page.Body.String(), "不会覆盖或自动清理旧备份") {
		t.Fatal("backup page should keep only the backup button without explanatory paragraphs")
	}
	if !strings.Contains(page.Body.String(), "task-progress.js") {
		t.Fatal("backup page does not load task-progress.js; the job card cannot poll")
	}

	form := url.Values{"token": {"test-backup-token"}, "_csrf": {csrf}}
	create := request(h, http.MethodPost, "/admin/backups", strings.NewReader(form.Encode()), cookie, csrf, false)
	if create.Code != http.StatusSeeOther {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body.String())
	}
	loc := create.Header().Get("Location")
	if !strings.HasPrefix(loc, "/admin/backups?job=") {
		t.Fatalf("create redirect=%q", loc)
	}
	jobID := strings.TrimPrefix(loc, "/admin/backups?job=")

	deadline := time.Now().Add(20 * time.Second)
	var snap jobs.Snapshot
	for {
		state := request(h, http.MethodGet, "/admin/backups/state?job="+url.QueryEscape(jobID), nil, cookie, "", false)
		if state.Code != http.StatusOK {
			t.Fatalf("state status=%d body=%s", state.Code, state.Body.String())
		}
		if err := json.Unmarshal(state.Body.Bytes(), &snap); err != nil {
			t.Fatal(err)
		}
		if snap.Status != jobs.StatusRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("backup job did not finish in 20s")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if snap.Status != jobs.StatusSucceeded {
		t.Fatalf("backup job status=%s errors=%+v", snap.Status, snap.Errors)
	}
	// 已完成的备份直接看列表即可，不再展示没有后续操作的进度卡和 0 MB 统计。
	jobPage := request(h, http.MethodGet, loc, nil, cookie, "", false)
	if jobPage.Code != http.StatusOK {
		t.Fatalf("completed backup page status=%d body=%s", jobPage.Code, jobPage.Body.String())
	}
	if strings.Contains(jobPage.Body.String(), "data-task-progress") {
		t.Fatal("completed backup page should not render the finished progress card")
	}
	if strings.Contains(jobPage.Body.String(), "体积(MB)") || strings.Contains(jobPage.Body.String(), "文件数") {
		t.Fatal("backup page should not render the old truncated size stats")
	}
	if got := latestAuditOutcome(t, db, "backup", "backup"); got != "success" {
		t.Fatalf("backup create audit outcome=%q, want success", got)
	}
	// 手动创建备份的审计与任务中心必须记录同一个来源 IP。
	var auditIP, taskIP string
	if err := db.QueryRow(
		`SELECT ip FROM audit_logs WHERE module = 'backup' AND action = 'backup' ORDER BY id DESC LIMIT 1`,
	).Scan(&auditIP); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(
		`SELECT client_ip FROM task_center_tasks WHERE id = ?`, jobID,
	).Scan(&taskIP); err != nil {
		t.Fatal(err)
	}
	if auditIP == "" || auditIP != taskIP {
		t.Fatalf("backup create audit ip=%q, task center ip=%q", auditIP, taskIP)
	}

	list := request(h, http.MethodGet, "/admin/backups", nil, cookie, "", false)
	name := backupName.FindString(list.Body.String())
	if name == "" {
		t.Fatalf("backup list has no archive: %s", list.Body.String())
	}
	if !strings.Contains(list.Body.String(), `data-confirm=`) || !strings.Contains(list.Body.String(), `data-confirm-tone="danger"`) {
		t.Fatal("backup delete form should ask for confirmation")
	}

	download := request(h, http.MethodGet, "/admin/backups/"+name+"/download", nil, cookie, "", false)
	if download.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", download.Code, download.Body.String())
	}
	if got := download.Header().Get("Content-Type"); got != "application/zip" {
		t.Fatalf("download content-type=%q", got)
	}
	if body := download.Body.Bytes(); len(body) < 2 || string(body[:2]) != "PK" {
		t.Fatalf("download is not a zip: %x", body)
	}
	if got := latestAuditOutcome(t, db, "backup", "download"); got != "success" {
		t.Fatalf("backup download audit outcome=%q, want success", got)
	}
	var downloadDetail string
	if err := db.QueryRow(
		`SELECT detail FROM audit_logs WHERE module = 'backup' AND action = 'download' ORDER BY id DESC LIMIT 1`,
	).Scan(&downloadDetail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(downloadDetail, `"phase":"started"`) {
		t.Fatalf("backup download audit detail=%s, want phase=started", downloadDetail)
	}

	del := request(h, http.MethodPost, "/admin/backups/"+name+"/delete", nil, cookie, csrf, false)
	if del.Code != http.StatusSeeOther {
		t.Fatalf("delete status=%d body=%s", del.Code, del.Body.String())
	}
	flashName := "gw_flash"
	if i := strings.LastIndex(cfg.Addr, ":"); i >= 0 && i+1 < len(cfg.Addr) {
		flashName += "_" + cfg.Addr[i+1:]
	}
	flashCookie := cookieNamed(del, flashName)
	if flashCookie == nil || flashCookie.Value == "" {
		t.Fatal("successful delete did not set a flash cookie")
	}
	afterDelete := requestExtraCookies(h, http.MethodGet, "/admin/backups", []*http.Cookie{cookie, flashCookie})
	if afterDelete.Code != http.StatusOK || !strings.Contains(afterDelete.Body.String(), "备份已删除") {
		t.Fatalf("backup delete flash not rendered: status=%d", afterDelete.Code)
	}
	gone := request(h, http.MethodGet, "/admin/backups/"+name+"/download", nil, cookie, "", false)
	if gone.Code != http.StatusNotFound {
		t.Fatalf("deleted backup download status=%d", gone.Code)
	}
	if got := latestAuditOutcome(t, db, "backup", "delete"); got != "success" {
		t.Fatalf("backup delete audit outcome=%q, want success", got)
	}
}

// 备份列表支持多选与批量删除：底部出现批量删除栏，删除完成后保留未选中的备份。
func TestBackupEmptyStateUsesPublicComponents(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")

	res := request(h, http.MethodGet, "/admin/backups", nil, cookie, "", false)
	if res.Code != http.StatusOK {
		t.Fatalf("empty backup page status=%d body=%s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	for _, want := range []string{
		`data-ui-backup-toolbar`, `ui-toolbar-left`, `立即备份`,
		`id="backups"`, `class="ui-empty-state`, `还没有备份文件`,
		`必须停服务后手工恢复`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("empty backup page missing %q", want)
		}
	}
	if strings.Contains(body, `ui-page-actions`) {
		t.Fatal("backup toolbar should use the shared .ui-toolbar layout")
	}
	if strings.Contains(body, `ui-pagination`) || strings.Contains(body, `id="backups-batch"`) {
		t.Fatal("empty backup page should not render batch actions or pagination")
	}
}

func TestBackupBatchDelete(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := makeSession(t, db, cfg, "admin")

	dir := filepath.Join(cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	names := []string{
		"backup-20260101-000001.zip",
		"backup-20260101-000002.zip",
		"backup-20260101-000003.zip",
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("not-a-real-zip"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	list := request(h, http.MethodGet, "/admin/backups", nil, cookie, "", false)
	if list.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	body := list.Body.String()
	for _, want := range []string{
		`id="backups-batch"`, `action="/admin/backups/batch"`,
		`data-ui-batch-all="backups-batch"`, `data-ui-batch-row="backups-batch"`,
		`name="names"`, `value="` + names[0] + `"`, "全选本页",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("backup list missing %q", want)
		}
	}

	form := url.Values{
		"_csrf":        {csrf},
		"batch_action": {"delete"},
		"names":        {names[0], names[1], names[0]},
		"page":         {"1"},
		"page_size":    {"10"},
	}
	rec := request(h, http.MethodPost, "/admin/backups/batch", strings.NewReader(form.Encode()), cookie, csrf, false)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("batch delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/admin/backups?page=1&page_size=10" {
		t.Fatalf("batch delete redirect=%q", loc)
	}
	for i, name := range names {
		_, err := os.Lstat(filepath.Join(dir, name))
		if i < 2 && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("selected backup %s still exists: %v", name, err)
		}
		if i == 2 && err != nil {
			t.Fatalf("unselected backup %s was removed: %v", name, err)
		}
	}
	var audits int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM audit_logs WHERE module = 'backup' AND action = 'delete' AND outcome = 'success'`,
	).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if audits != 2 {
		t.Fatalf("batch delete audit count=%d, want 2", audits)
	}

	for _, tc := range []struct {
		name string
		form url.Values
	}{
		{"empty", url.Values{"_csrf": {csrf}, "batch_action": {"delete"}}},
		{"action", url.Values{"_csrf": {csrf}, "batch_action": {"enable"}, "names": {names[2]}}},
		{"path", url.Values{"_csrf": {csrf}, "batch_action": {"delete"}, "names": {"../escape.zip"}}},
	} {
		bad := request(h, http.MethodPost, "/admin/backups/batch", strings.NewReader(tc.form.Encode()), cookie, csrf, false)
		if bad.Code != http.StatusBadRequest {
			t.Fatalf("batch %s status=%d, want 400 body=%s", tc.name, bad.Code, bad.Body.String())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, names[2])); err != nil {
		t.Fatalf("invalid batch request removed remaining backup: %v", err)
	}
}

// 备份列表必须分页，避免备份积累后页面无限变长。
func TestBackupListPagination(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")

	dir := filepath.Join(cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("backup-20260101-0000%02d.zip", i)
		if err := os.WriteFile(filepath.Join(dir, name), []byte("PK\x03\x04"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	page1 := request(h, http.MethodGet, "/admin/backups", nil, cookie, "", false)
	if page1.Code != http.StatusOK {
		t.Fatalf("page 1 status=%d body=%s", page1.Code, page1.Body.String())
	}
	body1 := page1.Body.String()
	if got := strings.Count(body1, "data-ui-row"); got != 10 {
		t.Fatalf("page 1 rows=%d, want 10", got)
	}
	if !strings.Contains(body1, "ui-pagination") || !strings.Contains(body1, "共 <strong>25</strong> 条") {
		t.Fatal("backup page is missing pagination with total count")
	}
	for _, want := range []string{
		`data-ui-backup-toolbar`, `ui-list-card`, `ui-batch-actions`,
		`class="ui-link-btn"`, `href="/admin/backups/backup-20260101-000024.zip/download"`,
		`class="ui-link-btn ui-link-btn--danger"`, `data-confirm=`, `data-confirm-tone="danger"`,
	} {
		if !strings.Contains(body1, want) {
			t.Fatalf("backup list missing %q", want)
		}
	}
	if strings.Contains(body1, `ui-page-actions`) {
		t.Fatal("backup toolbar should use the shared .ui-toolbar layout")
	}
	if strings.Contains(body1, `ui-btn--secondary" href="/admin/backups/`) || strings.Contains(body1, `ui-btn--danger">删除`) {
		t.Fatal("backup row actions should use ui-link-btn variants")
	}
	if !strings.Contains(body1, "page=2") || !strings.Contains(body1, "page_size=10") {
		t.Fatal("backup pagination is missing page/page_size links")
	}

	page2 := request(h, http.MethodGet, "/admin/backups?page=2&page_size=10", nil, cookie, "", false)
	if page2.Code != http.StatusOK {
		t.Fatalf("page 2 status=%d", page2.Code)
	}
	body2 := page2.Body.String()
	if got := strings.Count(body2, "data-ui-row"); got != 10 {
		t.Fatalf("page 2 rows=%d, want 10", got)
	}
	if body1 == body2 {
		t.Fatal("page 2 returned the same rows as page 1")
	}

	page3 := request(h, http.MethodGet, "/admin/backups?page=3&page_size=10", nil, cookie, "", false)
	if got := strings.Count(page3.Body.String(), "data-ui-row"); got != 5 {
		t.Fatalf("page 3 rows=%d, want 5", got)
	}

	large := request(h, http.MethodGet, "/admin/backups?page_size=100", nil, cookie, "", false)
	if got := strings.Count(large.Body.String(), "data-ui-row"); got != 25 {
		t.Fatalf("page_size=100 rows=%d, want 25", got)
	}
}

// 删除失败也要留下真实结果，不能先写成功审计。
func TestBackupDeleteFailureAudit(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, csrf := makeSession(t, db, cfg, "admin")

	name := "backup-20260101-000000.zip"
	dir := filepath.Join(cfg.DataDir, "backups", name)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	del := request(h, http.MethodPost, "/admin/backups/"+name+"/delete", nil, cookie, csrf, false)
	if del.Code != http.StatusInternalServerError {
		t.Fatalf("delete directory status=%d, want 500", del.Code)
	}
	if got := latestAuditOutcome(t, db, "backup", "delete"); got != "failure" {
		t.Fatalf("backup delete failure audit outcome=%q, want failure", got)
	}
}

func latestAuditOutcome(t *testing.T, db *sql.DB, module, action string) string {
	t.Helper()
	var outcome string
	err := db.QueryRow(
		`SELECT outcome FROM audit_logs WHERE module = ? AND action = ? ORDER BY id DESC LIMIT 1`,
		module, action,
	).Scan(&outcome)
	if err != nil {
		t.Fatalf("read audit %s/%s: %v", module, action, err)
	}
	return outcome
}
