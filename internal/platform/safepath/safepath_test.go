package safepath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 不存在的路径是正常情况：随后会被创建。
func TestDirAndFileAcceptMissingPaths(t *testing.T) {
	root := t.TempDir()
	if err := Dir(filepath.Join(root, "data"), "数据目录"); err != nil {
		t.Fatalf("missing dir rejected: %v", err)
	}
	if err := File(filepath.Join(root, "data", "db", "goweb.db"), "数据库"); err != nil {
		t.Fatalf("missing file rejected: %v", err)
	}
}

func TestDirAcceptsRealDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Dir(dir, "数据目录"); err != nil {
		t.Fatalf("real dir rejected: %v", err)
	}
}

// 目录位置放了一个普通文件时不能当作目录继续往下用。
func TestDirRejectsRegularFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "data")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Dir(path, "数据目录"); err == nil || !strings.Contains(err.Error(), "不是目录") {
		t.Fatalf("want not-a-directory error, got %v", err)
	}
}

func TestFileRejectsDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "goweb.db")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := File(path, "数据库"); err == nil || !strings.Contains(err.Error(), "不是普通文件") {
		t.Fatalf("want not-a-regular-file error, got %v", err)
	}
}

func TestFileAcceptsRegularFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "goweb.db")
	if err := os.WriteFile(path, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := File(path, "数据库"); err != nil {
		t.Fatalf("regular file rejected: %v", err)
	}
}

// 与外部文件共享 inode 时拒绝：改权限会连带改到对方，写入也会被对方看见。
// Windows 上 os.Link 不需要特权，这条用例同时验证 Links 的句柄实现。
func TestFileRejectsHardlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "shared.db")
	if err := os.WriteFile(target, []byte("shared"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "goweb.db")
	if err := os.Link(target, link); err != nil {
		t.Skipf("hardlink not supported here: %v", err)
	}
	if err := File(link, "数据库"); err == nil || !strings.Contains(err.Error(), "硬链接") {
		t.Fatalf("want hardlink rejection, got %v", err)
	}
}

// 单链接的文件必须照常通过，避免把正常数据库误判。
func TestFileAcceptsSingleLink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "goweb.db")
	if err := os.WriteFile(path, []byte("sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := Links(path)
	if err != nil {
		t.Fatalf("Links: %v", err)
	}
	if n != 1 {
		t.Fatalf("links = %d, want 1", n)
	}
}
