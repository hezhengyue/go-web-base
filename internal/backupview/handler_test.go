package backupview

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/your-org/go-web-base/internal/platform/backup"
)

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error {
	d.deadline = t
	return nil
}

func TestBackupDownloadTimeout(t *testing.T) {
	if got := backupDownloadTimeout(0); got != backupDownloadBaseTimeout {
		t.Fatalf("timeout(0) = %s, want %s", got, backupDownloadBaseTimeout)
	}
	if got := backupDownloadTimeout(1); got <= backupDownloadBaseTimeout {
		t.Fatalf("timeout(1) = %s, want more than base", got)
	}
	if got := backupDownloadTimeout(500 << 20); got != 2120*time.Second {
		t.Fatalf("timeout(500MiB) = %s, want 35m20s", got)
	}
	if got := backupDownloadTimeout(1 << 40); got != backupDownloadMaxTimeout {
		t.Fatalf("timeout(1TiB) = %s, want cap %s", got, backupDownloadMaxTimeout)
	}
}

// 下载本身必须延长写截止时间；否则大文件会在全局 40 秒 WriteTimeout 处断开。
func TestBackupDownloadExtendsWriteDeadline(t *testing.T) {
	dir := t.TempDir()
	store := backup.NewStore(dir)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	name := "backup-20260101-000000.zip"
	if err := os.WriteFile(filepath.Join(store.Dir(), name), []byte("PK\x03\x04test"), 0600); err != nil {
		t.Fatal(err)
	}

	h := New(store, nil, nil, nil, nil, slog.Default())
	req := httptest.NewRequest(http.MethodGet, "/admin/backups/"+name+"/download", nil)
	req.SetPathValue("name", name)
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	before := time.Now()
	h.download(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.deadline.IsZero() || !rec.deadline.After(before.Add(time.Minute)) {
		t.Fatalf("write deadline=%s, not extended for backup download", rec.deadline)
	}
}

// 默认 opener 必须是 safepath.OpenFile：目录、符号链接、多硬链接都不能被
// 当成归档打开。这里用目录覆盖最常见的一种，其他分支在 safepath 包内测试。
func TestDefaultOpenerRejectsNonRegularFile(t *testing.T) {
	dir := t.TempDir()
	store := backup.NewStore(dir)
	if err := store.Ensure(); err != nil {
		t.Fatal(err)
	}
	h := New(store, nil, nil, nil, nil, slog.Default())
	f, err := h.opener(store.Dir())
	if err == nil {
		f.Close()
		t.Fatal("default opener accepted a directory as a backup archive")
	}
}
