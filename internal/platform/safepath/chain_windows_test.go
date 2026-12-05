//go:build windows

package safepath

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Windows 上的目录联接普通用户就能建，而且在 Lstat 里既不是目录也不是
// 符号链接，必须按 Reparse Point 拒绝。这里覆盖"中间某一级是联接"的情况。
func TestDirRejectsJunctionAsParent(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(data, "media")
	// mklink 是 cmd 内建命令，普通用户即可创建目录联接。
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", media, outside).CombinedOutput(); err != nil {
		t.Skipf("cannot create junction: %v %s", err, out)
	}

	if err := Dir(filepath.Join(media, "branding"), "品牌目录"); err == nil {
		t.Fatal("Dir accepted a junction parent directory")
	}
	if err := File(filepath.Join(media, "branding", "logo.png"), "品牌图片"); err == nil {
		t.Fatal("File accepted a path below a junction parent")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("nothing should be created outside, got %v (err=%v)", entries, err)
	}
}
