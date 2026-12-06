package tests

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMultipartCSRFTokenIsReadFromBody 守住一个真实踩过的坑：上传表单是
// multipart/form-data，而 CSRF 中间件原来只调 ParseForm，正文根本没被解析，
// _csrf 永远是空值 —— 任何超过阈值前的上传都会先撞上 403。
// 这里既不带 X-CSRF-Token 头，也只把令牌放在表单字段里。
func TestMultipartCSRFTokenIsReadFromBody(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("_csrf", csrf); err != nil {
		t.Fatal(err)
	}
	// 2 MiB 足以越过通用 1 MiB 上限，同时仍落在 multipart 内存阈值内。
	fw, err := mw.CreateFormFile("site_logo_file", "sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte("x"), 2<<20)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	// 只有显式上传路由才放宽到 3 MiB；这里按真实上传路径发。
	req := httptest.NewRequest(http.MethodPost, "/admin/settings", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	// 表单本身缺必填字段，所以不是 2xx；关键是令牌被读到了 —— 不再是 403，
	// 也没有被通用体积上限拦成 413。
	if rec.Code == http.StatusForbidden {
		t.Fatalf("multipart with a body _csrf field was rejected: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("2 MiB multipart body hit the general limit: %d", rec.Code)
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("unexpected content type: %q", rec.Header().Get("Content-Type"))
	}
}

// Content-Type 的媒体类型大小写不敏感（RFC 9110）。CSRF 中间件与上传匹配器
// 都必须用 MIME 解析判断，而不是比较字符串前缀。
func TestMultipartCSRFAcceptsMixedCaseContentType(t *testing.T) {
	db, cfg := newDB(t)
	mustExec(t, db, `UPDATE users SET must_change_password = 0 WHERE username = 'admin'`)
	cookie, csrf := makeSession(t, db, cfg, "admin")
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("_csrf", csrf); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("site_logo_file", "sample.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte("x"), 2<<20)); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	contentType := strings.Replace(mw.FormDataContentType(), "multipart/form-data", "MulTiPart/Form-Data", 1)
	req := httptest.NewRequest(http.MethodPost, "/admin/settings", &body)
	req.Header.Set("Content-Type", contentType)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code == http.StatusForbidden {
		t.Fatalf("mixed-case multipart was rejected: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Code == http.StatusRequestEntityTooLarge {
		t.Fatalf("mixed-case multipart lost the upload body limit: %d", rec.Code)
	}
}
