package tests

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/your-org/go-web-base/internal/platform/settings"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/web/applayout"
	"github.com/your-org/go-web-base/internal/web/branding"
)

// 1×1 透明 PNG，用来走真实的上传链路。
var tinyPNG = func() []byte {
	data, _ := base64.StdEncoding.DecodeString(
		"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==")
	return data
}()

func uploadForm(t *testing.T, fields map[string]string, fileField, fileName string, data []byte) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	fw, err := w.CreateFormFile(fileField, fileName)
	if err != nil {
		t.Fatalf("create file field: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	return &buf, w.FormDataContentType()
}

// 管理员上传 Logo：文件落到 data/media/branding、设置里只存文件名、登录页直接
// 渲染图片地址，浏览器图标会接管 /favicon.ico。
func TestBrandingUploadFlow(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}
	// 布局缓存是进程级全局变量，测试结束后复原，避免影响同一包里的其他用例。
	t.Cleanup(func() {
		applayout.SetBranding("", "")
		applayout.SetSiteName("")
	})
	cookie, csrf := login(t, h, db, "admin", testPassword)
	// 测试库种下的管理员首次登录需要改密，先清掉该标记才能访问设置页。
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)

	body, ctype := uploadForm(t, map[string]string{"_csrf": csrf}, "site_logo_file", "logo.png", tinyPNG)
	req := httptest.NewRequest(http.MethodPost, "/admin/settings", body)
	req.Header.Set("Content-Type", ctype)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("upload status = %d loc=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/admin/settings" {
		t.Fatalf("upload redirected to %q, want /admin/settings", loc)
	}

	name := settingsValue(t, db, "site_logo")
	if !strings.HasPrefix(name, "logo-") || !strings.HasSuffix(name, ".png") {
		t.Fatalf("site_logo = %q, want generated logo-*.png", name)
	}
	// 通过公开路径取回，内容类型来自文件后缀。
	get := httptest.NewRequest(http.MethodGet, "/branding/"+name, nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, get)
	if getRec.Code != http.StatusOK || getRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("serve logo = %d %q", getRec.Code, getRec.Header().Get("Content-Type"))
	}
	if !bytes.Equal(getRec.Body.Bytes(), tinyPNG) {
		t.Fatal("served logo bytes differ from upload")
	}
	// 布局已经换成图片版品牌：登录页也应该出现这个地址。
	page := httptest.NewRequest(http.MethodGet, "/login", nil)
	pageRec := httptest.NewRecorder()
	h.ServeHTTP(pageRec, page)
	if !strings.Contains(pageRec.Body.String(), "/branding/"+name) {
		t.Fatal("login page does not render the uploaded logo")
	}
	// 没配图标时 /favicon.ico 保持 404。
	fav := httptest.NewRequest(http.MethodGet, "/favicon.ico", nil)
	favRec := httptest.NewRecorder()
	h.ServeHTTP(favRec, fav)
	if favRec.Code != http.StatusNotFound {
		t.Fatalf("favicon without upload = %d, want 404", favRec.Code)
	}

	// 上传浏览器图标后，/favicon.ico 跳转到品牌目录。
	body, ctype = uploadForm(t, map[string]string{"_csrf": csrf}, "site_favicon_file", "icon.png", tinyPNG)
	req = httptest.NewRequest(http.MethodPost, "/admin/settings", body)
	req.Header.Set("Content-Type", ctype)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("icon upload status = %d body=%s", rec.Code, rec.Body.String())
	}
	icon := settingsValue(t, db, "site_favicon")
	if !strings.HasPrefix(icon, "favicon-") {
		t.Fatalf("site_favicon = %q", icon)
	}
	fav = httptest.NewRequest(http.MethodGet, "/favicon.ico", nil)
	favRec = httptest.NewRecorder()
	h.ServeHTTP(favRec, fav)
	if favRec.Code != http.StatusFound || favRec.Header().Get("Location") != "/branding/"+icon {
		t.Fatalf("favicon redirect = %d %q", favRec.Code, favRec.Header().Get("Location"))
	}

	// 伪装成图片的文本文件必须被内容检查拦下，且不写库。
	body, ctype = uploadForm(t, map[string]string{"_csrf": csrf}, "site_logo_file", "fake.png", []byte("not an image"))
	req = httptest.NewRequest(http.MethodPost, "/admin/settings", body)
	req.Header.Set("Content-Type", ctype)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("fake image status = %d, want 400", rec.Code)
	}
	if got := settingsValue(t, db, "site_logo"); got != name {
		t.Fatalf("site_logo changed after rejected upload: %q", got)
	}

	// SVG 不再接受新上传：只检查开头 "<" 不能证明内容安全。
	body, ctype = uploadForm(t, map[string]string{"_csrf": csrf}, "site_logo_file",
		"logo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`))
	req = httptest.NewRequest(http.MethodPost, "/admin/settings", body)
	req.Header.Set("Content-Type", ctype)
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("SVG upload status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "不再支持 SVG") {
		t.Fatalf("SVG rejection message = %s", rec.Body.String())
	}
	if got := settingsValue(t, db, "site_logo"); got != name {
		t.Fatalf("site_logo changed after SVG rejection: %q", got)
	}

	// 清除图片和上传一样走主保存表单：勾选清除后必须点保存才生效。
	clearForm := url.Values{
		"site_logo_clear": {"1"}, "_csrf": {csrf},
	}
	req = httptest.NewRequest(http.MethodPost, "/admin/settings", strings.NewReader(clearForm.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("clear status = %d loc=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if got := settingsValue(t, db, "site_logo"); got != "" {
		t.Fatalf("site_logo after clear = %q, want empty", got)
	}
}

// 图片配置项只接受程序生成的文件名，清空表示回到默认样式。
func TestSettingsImageValueValidation(t *testing.T) {
	db, _ := newDB(t)
	ctx := context.Background()
	q := store.New(db)
	actor := settings.Actor{ID: 1, Name: "admin"}

	if _, err := settings.Update(ctx, db, q, nil, map[string]string{"site_logo": "logo-1234abcd.png"}, actor); err != nil {
		t.Fatalf("valid name rejected: %v", err)
	}
	for _, bad := range []string{"../goweb.db", "logo/../../evil.png", "logo-1234abcd.exe", "/etc/passwd"} {
		_, err := settings.Update(ctx, db, q, nil, map[string]string{"site_logo": bad}, actor)
		if !errors.Is(err, settings.ErrInvalidSetting) {
			t.Fatalf("site_logo=%q err = %v, want ErrInvalidSetting", bad, err)
		}
	}
	if _, err := settings.Update(ctx, db, q, nil, map[string]string{"site_logo": ""}, actor); err != nil {
		t.Fatalf("clear rejected: %v", err)
	}
	if got := settingsValue(t, db, "site_logo"); got != "" {
		t.Fatalf("site_logo after clear = %q, want empty", got)
	}
}

// 品牌目录只允许平铺文件名：目录索引、子目录与路径穿越一律 404。
func TestBrandingHandlerRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	name, err := branding.Save(dir, "logo", ".png", tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	h := branding.Handler(dir)
	for _, path := range []string{"/branding/", "/branding/../goweb.db", "/branding/" + url.PathEscape("../goweb.db"), "/branding/sub/logo.png"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", path, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/branding/"+name, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid file = %d, want 200", rec.Code)
	}
}

func settingsValue(t *testing.T, db *sql.DB, key string) string {
	t.Helper()
	var value string
	if err := db.QueryRowContext(context.Background(),
		`SELECT value FROM app_settings WHERE key = ?`, key).Scan(&value); err != nil {
		t.Fatalf("get setting %s: %v", key, err)
	}
	return value
}
