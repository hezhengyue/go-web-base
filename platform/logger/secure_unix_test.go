//go:build unix

package logger

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 旧版留下的 0755 日志目录必须被收紧：MkdirAll 不会改动已存在目录的权限，
// 其他本地用户可写的话就能预先放一个同名日志文件。
func TestNewWithDirTightensExistingLogDir(t *testing.T) {
	appDir := t.TempDir()
	dir := filepath.Join(appDir, "data", "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	NewWithDir("dev", appDir).Info("hello")

	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("log dir mode = %04o, want 0700", fi.Mode().Perm())
	}
}

// 当天日志被换成符号链接时不能跟随写入，外部文件必须保持原样。
func TestNewWithDirRefusesSymlinkedLogFile(t *testing.T) {
	appDir := t.TempDir()
	dir := filepath.Join(appDir, "data", "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	target := filepath.Join(outside, "victim.log")
	if err := os.WriteFile(target, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(dir, "app-"+time.Now().Format("20060102")+".log")
	if err := os.Symlink(target, name); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	NewWithDir("dev", appDir).Info("secret-marker")

	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "secret-marker") {
		t.Fatal("log was written through a symlink to an external file")
	}
	if string(data) != "original\n" {
		t.Fatalf("external file changed: %q", data)
	}
}
