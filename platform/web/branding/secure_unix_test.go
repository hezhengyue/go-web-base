//go:build unix

package branding

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// 品牌目录被换成符号链接时拒绝保存：上传的图片不能落到链接目标里。
func TestSaveRefusesSymlinkedDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "branding")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	if _, err := Save(link, "logo", ".png", []byte("png")); err == nil {
		t.Fatal("Save wrote through a symlinked branding dir")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("files were created outside: %v", entries)
	}
}

// /branding/ 不能通过符号链接读出 data/ 之外的文件。
func TestHandlerRefusesSymlinkedFile(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(victim, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	name := "logo-abc12345.png"
	if err := os.Symlink(victim, filepath.Join(dir, name)); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	rec := httptest.NewRecorder()
	Handler(dir).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/branding/"+name, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if body := rec.Body.String(); body != "" && body != "404 page not found\n" {
		t.Fatalf("leaked body: %q", body)
	}
}

// data/media 被换成符号链接（branding 本身还是真实目录）时同样要拒绝：
// 只查最后一级会漏过去。
func TestSaveRefusesSymlinkedParentDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(data, "media")
	if err := os.Symlink(outside, media); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	if _, err := Save(filepath.Join(media, "branding"), "logo", ".png", []byte("png")); err == nil {
		t.Fatal("Save wrote below a symlinked parent directory")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("nothing should be created outside, got %v (err=%v)", entries, err)
	}
}

// 读路径同样不能穿过父目录链接：data/media 指向外部时 /branding/ 必须 404。
func TestHandlerRefusesSymlinkedParentDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	data := filepath.Join(root, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "logo-abc12345.png"
	if err := os.MkdirAll(filepath.Join(outside, "branding"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "branding", name), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	media := filepath.Join(data, "media")
	if err := os.Symlink(outside, media); err != nil {
		t.Skipf("symlink not supported here: %v", err)
	}

	rec := httptest.NewRecorder()
	Handler(filepath.Join(media, "branding")).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/branding/"+name, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
