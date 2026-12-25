//go:build unix

package safepath

import (
	"os"
	"path/filepath"
	"testing"
)

// 文件在 Lstat 之后被换成符号链接时，O_NOFOLLOW 让 open 直接失败，
// 不会写到链接目标。这里直接验证 open 这一层。
func TestOpenFileRefusesSymlinkAtOpenTime(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.log")
	if err := os.WriteFile(victim, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "app.log")
	if err := os.Symlink(victim, path); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	if _, err := OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600, "日志文件"); err == nil {
		t.Fatal("OpenFile followed a symlink")
	}
	data, err := os.ReadFile(victim)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "original" {
		t.Fatalf("external file changed: %q", data)
	}
}

// 正常文件必须照常打开，避免保护逻辑误伤。
func TestOpenFileWritesRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	f, err := OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600, "日志文件")
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	if _, err := f.WriteString("hello\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "hello\n" {
		t.Fatalf("content = %q", data)
	}
}
