// Package httpx provides buffered templ rendering and small HTTP helpers.
package httpx

import (
	"bytes"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"goweb/internal/web/static"
)

// Toast 通过 HX-Trigger 让前端弹一条 Toast，不切换当前页面。
// duration 为毫秒，0 表示常驻，需要用户手动关闭。
//
// HTTP 头按 ISO-8859-1 解释，直接塞中文会变乱码；这里用 QuoteToASCII
// 把文案转成 \uXXXX，保证头部只含 ASCII。
func Toast(w http.ResponseWriter, message, tone string, duration int) {
	payload := fmt.Sprintf(`{"gw:toast":{"message":%s,"tone":%q,"duration":%d}}`,
		strconv.QuoteToASCII(message), tone, duration)
	w.Header().Set("HX-Trigger", payload)
}

// Render renders into a bytes.Buffer first. No header, Content-Type or status
// is written unless rendering succeeded, so a template failure can still be
// converted into a clean 500 by the recovery middleware.
func Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		return fmt.Errorf("render template: %w", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// RenderOr500 renders c and writes a clean 500 only when the template fails
// to render. A write failure happens after WriteHeader has committed the
// response (typically a client disconnect); in that case we just return the
// error and never try to append a second response.
func RenderOr500(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return fmt.Errorf("render template: %w", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// ParseForm parses the request form and reports whether the caller may
// continue. MaxBytesReader errors become 413, all other errors 400. Returns
// false after writing the error response, so callers can simply `return`.
//
// It only handles application/x-www-form-urlencoded. For multipart/form-data
// (file uploads) use ParseMultipartForm: ParseForm leaves the body unread, so
// every field would look empty.
func ParseForm(w http.ResponseWriter, r *http.Request) bool {
	if err := r.ParseForm(); err != nil {
		writeFormError(w, err)
		return false
	}
	return true
}

// ParseMultipartForm is ParseForm for multipart/form-data requests. Parsing is
// idempotent: a second call (middleware then handler) returns immediately.
func ParseMultipartForm(w http.ResponseWriter, r *http.Request, maxMemory int64) bool {
	if err := r.ParseMultipartForm(maxMemory); err != nil {
		writeFormError(w, err)
		return false
	}
	return true
}

func writeFormError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		http.Error(w, "请求内容过大", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "请求参数不合法", http.StatusBadRequest)
}

// Error writes a minimal, information-free error page. htmx requests get only
// the error fragment: htmx-config marks 4xx/5xx responses as non-swappable,
// so shipping a whole document is pointless, and a fragment stays harmless if
// a future config ever allows one of those responses to be swapped. The
// fragment matches components.Errors so it can replace #form-errors via
// outerHTML without nesting a document inside the page.
func Error(w http.ResponseWriter, r *http.Request, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	msg := htmlEscape(message)
	if IsHTMX(r) {
		// 表单校验错误落在 #form-errors 上，显示在字段下方。
		_, _ = fmt.Fprintf(w, `<div id="form-errors" class="errors" role="alert">%s</div>`, msg)
		return
	}
	// 整页错误也走弹框，和成功提示、二次确认保持一致的观感。
	title := "操作未完成"
	tone := "warn"
	switch status {
	case http.StatusForbidden:
		title, tone = "没有权限", "error"
	case http.StatusNotFound:
		title = "页面不存在"
	case http.StatusServiceUnavailable:
		title, tone = "服务暂时不可用", "error"
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">`+
		`<meta name="viewport" content="width=device-width, initial-scale=1">`+
		`<title>%d · %s</title><link rel="stylesheet" href="%s">`+
		`<script src="%s" defer></script></head>`+
		`<body><dialog class="modal %s" data-auto-open><div class="modal-card">`+
		`<div class="modal-head"><span class="modal-icon" aria-hidden="true">!</span><strong>%s</strong></div>`+
		`<p class="modal-body">%s</p>`+
		`<div class="modal-acts"><a class="btn" href="/">返回首页</a></div>`+
		`</div></dialog></body></html>`,
		status, htmlEscape(title), static.Asset("app.css"), static.Asset("dialog.js"), tone, htmlEscape(title), msg)
}

// IsHTMX reports whether the request was issued by htmx.
// IsHTMX reports whether the request came from htmx.
func IsHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// IsMultipartForm 用 MIME 解析判断 Content-Type 是否为 multipart/form-data。
// 媒体类型大小写不敏感，也允许带 boundary 等参数；不用字符串前缀比较，
// 避免把 "multipart/form-datax" 这类值也放进来，或者因为大小写不同把一个
// 合法上传当成普通表单。CSRF、上传限额、系统设置保存必须共用这一个判断。
func IsMultipartForm(r *http.Request) bool {
	if r == nil {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && strings.EqualFold(mediaType, "multipart/form-data")
}

func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&#34;")
	s = strings.ReplaceAll(s, "'", "&#39;")
	return s
}
