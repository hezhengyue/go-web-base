//go:build unix

package safepath

import (
	"os"
	"path/filepath"
	"strings"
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
		if _, err := Dir(path, "品牌目录"); err == nil {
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

	if _, err := File(filepath.Join(data, "db", "nested", "goweb.db"), "数据库"); err == nil {
		t.Fatal("File accepted a symlinked parent directory")
	}
}

// 中间目录是符号链接 + 路径里带 ".." 的组合：无论省略还是保留 ".."，
// 都不能通过。这条用例锁定"拒绝 .."这个前提，避免以后又把 Clean 放回来。
func TestRejectsSymlinkWithDotDot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "branding"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(data, "media")); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	// 内核会先跟随 media 再处理 ".."，落到 outside/branding；
	// 而 Clean 会折成 data/branding。两条路径必须都被拒绝。
	// filepath.Join 会自己 Clean 掉 ".."，这里用字符串拼原始路径。
	for _, path := range []string{
		filepath.FromSlash(data + "/media/../branding"),
		filepath.FromSlash(data + "/media/../branding/logo.png"),
	} {
		if _, err := Dir(path, "品牌目录"); err == nil {
			t.Fatalf("Dir(%s) accepted a symlink + .. path", path)
		}
		if _, err := File(path, "品牌图片"); err == nil {
			t.Fatalf("File(%s) accepted a symlink + .. path", path)
		}
		if _, err := OpenFile(path, os.O_RDONLY, 0, "品牌图片"); err == nil {
			t.Fatalf("OpenFile(%s) accepted a symlink + .. path", path)
		}
	}
}

// OpenFile 必须拒绝最终文件本身是符号链接，读和写都一样。
func TestOpenFileRejectsSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	target := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "log.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}
	if _, err := OpenFile(link, os.O_RDONLY, 0, "日志文件"); err == nil {
		t.Fatal("OpenFile followed a symlinked file")
	}
	// 直接调底层 openFile，绕过 File() 的 Lstat 预检查：这条才真正验证
	// O_NOFOLLOW，而不是验证"预检查发现最终文件是链接"。
	if f, err := openFile(link, os.O_RDONLY, 0); err == nil {
		f.Close()
		t.Fatal("openFile followed a symlinked file (O_NOFOLLOW missing)")
	}
}

// OpenFile 拒绝带 ".." 的路径，即便目标本身真实存在。
// filepath.Join 会自己 Clean 掉 ".."，这里必须保留原始路径，否则测的是一条
// 不含 ".." 的正常路径，用例会以"OpenFile 成功"的形式失败。
func TestOpenFileRejectsDotDot(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "data", "log.txt")
	if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(real, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	path := root + sep + "data" + sep + ".." + sep + "data" + sep + "log.txt"
	// 目标本身是可读的普通文件，拒绝只能来自 ".." 这个组件。
	if _, err := OpenFile(real, os.O_RDONLY, 0, "日志文件"); err != nil {
		t.Fatalf("control case failed: %v", err)
	}
	if _, err := OpenFile(path, os.O_RDONLY, 0, "日志文件"); err == nil {
		t.Fatal("OpenFile accepted a .. component")
	} else if !strings.Contains(err.Error(), "..") {
		t.Fatalf("want a .. rejection, got %v", err)
	}
}

// 父目录是普通文件（不是目录）时也要拒绝，否则 MkdirAll 会报一个难懂的错。
func TestDirRejectsFileAsParent(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "data")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Dir(filepath.Join(blocker, "media", "branding"), "品牌目录"); err == nil {
		t.Fatal("Dir accepted a regular file as a parent directory")
	}
}
