package tests

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/internal/app"
)

// Opening the archive must happen before the success audit: injecting an
// opener that always fails has to produce 500 plus a failure/open_failed audit,
// and must never send the archive body.
//
// This used to be a Windows-only test that held the file with an exclusive
// CreateFile handle. Go's os.Open on Windows does not honour that share mode,
// so the test silently asserted nothing (the download returned 200). The
// opener is now an explicit injection point instead of an OS side effect.
func TestBackupDownloadOpenFailureAudit(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandlerWithOptions(cfg, db, app.Options{
		BackupOpener: func(string) (*os.File, error) {
			return nil, errors.New("stub: cannot open archive")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")

	name := "backup-20260101-000001.zip"
	dir := filepath.Join(cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("PK\x03\x04-test"), 0600); err != nil {
		t.Fatal(err)
	}

	download := request(h, http.MethodGet, "/admin/backups/"+name+"/download", nil, cookie, "", false)
	if download.Code != http.StatusInternalServerError {
		t.Fatalf("download status=%d, want 500: %s", download.Code, download.Body.String())
	}
	if strings.Contains(download.Body.String(), "PK") {
		t.Fatalf("archive body was sent despite open failure: %s", download.Body.String())
	}
	if got := latestAuditOutcome(t, db, "backup", "download"); got != "failure" {
		t.Fatalf("download audit outcome=%q, want failure", got)
	}
	var detail string
	if err := db.QueryRow(
		`SELECT detail FROM audit_logs WHERE module = 'backup' AND action = 'download' ORDER BY id DESC LIMIT 1`,
	).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"phase":"open_failed"`) {
		t.Fatalf("download failure detail=%s, want phase=open_failed", detail)
	}
}
