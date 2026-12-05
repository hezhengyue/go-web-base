//go:build unix

package safepath

import (
	"os"
	"path/filepath"
	"testing"
)

// 中间某级目录被换成符号链接时，最终目录本身仍是"真实目录"：只检查最后
// 一级会漏过去，写下去就进了链接目标。
func TestDirRejectsSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(data, "media")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	for _, path := range []string{
		filepath.Join(data, "media", "branding"),
		filepath.Join(data, "media", "branding", "logo.png"),
	} {
		if err := Dir(path, "品牌目录"); err == nil {
			t.Fatalf("Dir(%s) accepted a symlinked parent", path)
		}
	}
}

func TestFileRejectsSymlinkedParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(filepath.Join(data, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(data, "db", "nested")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	if err := File(filepath.Join(data, "db", "nested", "goweb.db"), "数据库"); err == nil {
		t.Fatal("File accepted a symlinked parent directory")
	}
}

// 父目录是普通文件（不是目录）时也要拒绝，否则 MkdirAll 会报一个难懂的错。
func TestDirRejectsFileAsParent(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "data")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Dir(filepath.Join(blocker, "media", "branding"), "品牌目录"); err == nil {
		t.Fatal("Dir accepted a regular file as a parent directory")
	}
}
