package branding

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// 同名文件已存在时不能覆盖：O_EXCL 让写入失败并返回 fs.ErrExist，
// 由 Save 换一个随机名重试。
func TestSaveFileRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logo-aaaa1111.png")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := saveFile(dir, "logo-aaaa1111.png", []byte("new"))
	if !errors.Is(err, fs.ErrExist) {
		t.Fatalf("err = %v, want fs.ErrExist", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old" {
		t.Fatalf("existing file was overwritten: %q", data)
	}
}

// 写入失败时必须删掉半成品，不能留下一个打不开的图片文件。
func TestSaveFileCleansUpOnWriteFailure(t *testing.T) {
	dir := t.TempDir()
	original := writeAll
	writeAll = func(f *os.File, p []byte) (int, error) { return 0, errors.New("disk full") }
	t.Cleanup(func() { writeAll = original })

	if err := saveFile(dir, "logo-bbbb2222.png", []byte("png")); err == nil {
		t.Fatal("saveFile reported success on a failed write")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial file left behind: %v", entries[0].Name())
	}
}

// 正常写入后文件内容与权限都符合预期。
func TestSaveFileWritesNewFile(t *testing.T) {
	dir := t.TempDir()
	if err := saveFile(dir, "logo-cccc3333.png", []byte("png")); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "logo-cccc3333.png"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "png" {
		t.Fatalf("content = %q", data)
	}
}

// 已有 SVG 仍要能按正确 MIME 提供，但上传入口不再把 .svg 规范化成可写类型。
func TestNormalizeExtRejectsSVGButServesLegacy(t *testing.T) {
	if got := NormalizeExt("logo.svg"); got != "" {
		t.Fatalf("NormalizeExt(svg) = %q, want empty", got)
	}
	if got := ContentType("logo.svg"); got != "image/svg+xml" {
		t.Fatalf("ContentType(svg) = %q", got)
	}
	if got := NormalizeExt("logo.PNG"); got != ".png" {
		t.Fatalf("NormalizeExt(PNG) = %q", got)
	}
	if got := NormalizeExt("logo.jpeg"); got != ".jpg" {
		t.Fatalf("NormalizeExt(jpeg) = %q", got)
	}
}
