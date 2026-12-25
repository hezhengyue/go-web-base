//go:build unix

package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/config"
)

// data/ 被换成符号链接时不写 breadcrumb：这个目录本身就是不可用的路径，
// 记录错误反而会把文件写进链接目标。
func TestWriteServiceErrorSkipsSymlinkedData(t *testing.T) {
	appDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(appDir, "data")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	var cfg config.Config
	cfg.SetAppDir(appDir)

	writeServiceError(cfg, "test", os.ErrPermission)

	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("wrote outside the app dir: %v (err=%v)", entries, err)
	}
}

// service-error.log 本身是符号链接时同样不写，外部文件保持原样。
func TestWriteServiceErrorSkipsSymlinkedFile(t *testing.T) {
	appDir := t.TempDir()
	data := filepath.Join(appDir, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.log")
	if err := os.WriteFile(victim, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(data, "service-error.log")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	var cfg config.Config
	cfg.SetAppDir(appDir)

	writeServiceError(cfg, "test", os.ErrPermission)

	b, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "original\n" {
		t.Fatalf("external file was written: %q", b)
	}
	if got := LastError(cfg); got != "" {
		t.Fatalf("LastError read through a symlink: %q", got)
	}
}

// 正常路径要能写能读，避免保护逻辑误伤排障能力。
func TestServiceErrorRoundTrip(t *testing.T) {
	appDir := t.TempDir()
	var cfg config.Config
	cfg.SetAppDir(appDir)

	writeServiceError(cfg, "app.Open", os.ErrDeadlineExceeded)

	got := LastError(cfg)
	if got == "" {
		t.Fatal("LastError returned empty after writeServiceError")
	}
	if !strings.Contains(got, "stage=app.Open") {
		t.Fatalf("breadcrumb = %q", got)
	}
}
