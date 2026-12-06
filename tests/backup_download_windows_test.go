//go:build windows

package tests

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Opening the archive must happen before the success audit. Hold the file with
// no sharing so the handler's os.Open fails after its Lstat check.
func TestBackupDownloadOpenFailureAudit(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	cookie, _ := makeSession(t, db, cfg, "admin")

	name := "backup-20260101-000001.zip"
	dir := filepath.Join(cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("PK\x03\x04-test"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("lock backup file: %v", err)
	}
	defer windows.CloseHandle(handle)

	download := request(h, http.MethodGet, "/admin/backups/"+name+"/download", nil, cookie, "", false)
	if download.Code != http.StatusInternalServerError {
		t.Fatalf("download status=%d, want 500: %s", download.Code, download.Body.String())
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
