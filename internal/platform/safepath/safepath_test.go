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
