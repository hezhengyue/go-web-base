package tests

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/jobs"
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
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "创建备份") {
		t.Fatalf("backup page status=%d body=%s", page.Code, page.Body.String())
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

	jobPage := request(h, http.MethodGet, loc, nil, cookie, "", false)
	if jobPage.Code != http.StatusOK || !strings.Contains(jobPage.Body.String(), "data-task-progress") {
		t.Fatalf("backup job page status=%d body=%s", jobPage.Code, jobPage.Body.String())
	}
	if !strings.Contains(jobPage.Body.String(), "/admin/backups/state?job=") {
		t.Fatal("backup job page is missing the state URL used by task-progress.js")
	}
	if !strings.Contains(jobPage.Body.String(), "data-task-reload-on-finish") {
		t.Fatal("backup job page should reload after a successful backup")
	}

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
	if got := latestAuditOutcome(t, db, "backup", "backup"); got != "success" {
		t.Fatalf("backup create audit outcome=%q, want success", got)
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
