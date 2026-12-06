package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestUploadPolicy(t *testing.T) *UploadPolicy {
	t.Helper()
	p, err := NewUploadPolicy(
		UploadRoute{Pattern: "POST /admin/settings", MaxBytes: 100, Timeout: 500 * time.Millisecond},
		UploadRoute{Pattern: "POST /persons/{id}/photo", MaxBytes: 200},
		UploadRoute{Pattern: "/persons/import", MaxBytes: 300},
	)
	if err != nil {
		t.Fatalf("NewUploadPolicy: %v", err)
	}
	return p
}

func TestUploadPolicyMatchesExactAndWildcardPaths(t *testing.T) {
	p := newTestUploadPolicy(t)
	const multipart = "multipart/form-data; boundary=x"
	cases := []struct {
		name   string
		method string
		path   string
		ctype  string
		want   bool
	}{
		{"exact path", http.MethodPost, "/admin/settings", multipart, true},
		{"wildcard with numeric id", http.MethodPost, "/persons/42/photo", multipart, true},
		{"wildcard with string id", http.MethodPost, "/persons/abc/photo", multipart, true},
		{"no method prefix defaults to POST", http.MethodPost, "/persons/import", multipart, true},
		{"wildcard is a single segment", http.MethodPost, "/persons/42/photo/extra", multipart, false},
		{"get is not an upload", http.MethodGet, "/admin/settings", multipart, false},
		{"json is not an upload", http.MethodPost, "/admin/settings", "application/json", false},
		{"unregistered path", http.MethodPost, "/unknown", multipart, false},
		{"loose prefix is not multipart", http.MethodPost, "/admin/settings", "multipart/form-datax", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("x"))
			req.Header.Set("Content-Type", tc.ctype)
			if _, ok := p.Match(req); ok != tc.want {
				t.Fatalf("Match(%s %s, %q) = %v, want %v", tc.method, tc.path, tc.ctype, ok, tc.want)
			}
		})
	}
}

func TestUploadPolicyRejectsBadRoutes(t *testing.T) {
	cases := []string{"", "GET /x", "PUT /x", "POST x", "POST /a /b"}
	for _, pattern := range cases {
		if _, err := NewUploadPolicy(UploadRoute{Pattern: pattern}); err == nil {
			t.Fatalf("NewUploadPolicy(%q) accepted an invalid pattern", pattern)
		}
	}
	// ServeMux 认为形状相同的通配符是冲突的，必须转成 error 而不是 panic。
	_, err := NewUploadPolicy(
		UploadRoute{Pattern: "POST /a/{id}"},
		UploadRoute{Pattern: "POST /a/{name}"},
	)
	if err == nil {
		t.Fatal("conflicting wildcard patterns were accepted")
	}
}

func TestUploadPolicyRejectsNegativeBudgets(t *testing.T) {
	cases := []struct {
		name  string
		route UploadRoute
	}{
		{"negative max bytes", UploadRoute{Pattern: "POST /a", MaxBytes: -1}},
		{"negative timeout", UploadRoute{Pattern: "POST /a", Timeout: -time.Second}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewUploadPolicy(tc.route); err == nil {
				t.Fatalf("NewUploadPolicy(%+v) accepted a negative budget", tc.route)
			}
		})
	}
	// 0 仍然表示"用默认值"，不能被当成错误。
	if _, err := NewUploadPolicy(UploadRoute{Pattern: "POST /a"}); err != nil {
		t.Fatalf("zero budgets rejected: %v", err)
	}
}

func TestUploadPolicyRoutesReportsCompiledPatterns(t *testing.T) {
	p := newTestUploadPolicy(t)
	routes := p.Routes()
	if len(routes) != 3 {
		t.Fatalf("routes = %+v", routes)
	}
	seen := map[string]bool{}
	for _, route := range routes {
		seen[route.Pattern] = true
	}
	for _, want := range []string{"POST /admin/settings", "POST /persons/{id}/photo", "POST /persons/import"} {
		if !seen[want] {
			t.Fatalf("missing compiled pattern %q in %+v", want, routes)
		}
	}
}

// TestMaxBodyWidensOnlyMatchedUploads 覆盖体积限制：命中路由用自己的
// MaxBytes，其余请求（包括同路径的非 multipart）继续用默认值。
func TestMaxBodyWidensOnlyMatchedUploads(t *testing.T) {
	const normal = 10
	p := newTestUploadPolicy(t)
	var readErr error
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	})
	h := MaxBody(normal, p)(inner)

	cases := []struct {
		name    string
		method  string
		path    string
		ctype   string
		size    int
		wantErr bool
	}{
		{"exact route within its limit", http.MethodPost, "/admin/settings", "multipart/form-data; boundary=x", 50, false},
		{"exact route over its limit", http.MethodPost, "/admin/settings", "multipart/form-data; boundary=x", 150, true},
		{"wildcard route uses its limit", http.MethodPost, "/persons/42/photo", "multipart/form-data; boundary=x", 150, false},
		{"wildcard route over its limit", http.MethodPost, "/persons/42/photo", "multipart/form-data; boundary=x", 250, true},
		{"json keeps normal limit", http.MethodPost, "/admin/settings", "application/json", 50, true},
		{"get keeps normal limit", http.MethodGet, "/admin/settings", "multipart/form-data; boundary=x", 50, true},
		{"unregistered keeps normal limit", http.MethodPost, "/unknown", "multipart/form-data; boundary=x", 50, true},
		{"small body always passes", http.MethodPost, "/unknown", "application/json", 5, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readErr = nil
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(strings.Repeat("a", tc.size)))
			req.Header.Set("Content-Type", tc.ctype)
			h.ServeHTTP(httptest.NewRecorder(), req)
			if tc.wantErr && readErr == nil {
				t.Fatalf("body size %d passed, want rejection", tc.size)
			}
			if !tc.wantErr && readErr != nil {
				t.Fatalf("body size %d rejected: %v", tc.size, readErr)
			}
		})
	}
}

// TestRequestTimeoutUsesSamePolicy 验证超时中间件与 MaxBody 用同一份匹配
// 结果：路由自己的 Timeout 优先，没写时用 upload 默认值。
func TestRequestTimeoutUsesSamePolicy(t *testing.T) {
	const normal, upload = 20 * time.Millisecond, 500 * time.Millisecond
	p := newTestUploadPolicy(t)
	h := RequestTimeoutWithUpload(normal, upload, p)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		if r.Context().Err() != nil {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name       string
		method     string
		path       string
		ctype      string
		wantStatus int
	}{
		{"route timeout wins", http.MethodPost, "/admin/settings", "multipart/form-data; boundary=x", http.StatusOK},
		{"route without timeout uses upload default", http.MethodPost, "/persons/42/photo", "multipart/form-data; boundary=x", http.StatusOK},
		{"json keeps normal timeout", http.MethodPost, "/admin/settings", "application/json", http.StatusGatewayTimeout},
		{"get keeps normal timeout", http.MethodGet, "/admin/settings", "multipart/form-data; boundary=x", http.StatusGatewayTimeout},
		{"unregistered keeps normal timeout", http.MethodPost, "/unknown", "multipart/form-data; boundary=x", http.StatusGatewayTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("x"))
			req.Header.Set("Content-Type", tc.ctype)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}

// AnyBody 登记用于 urlencoded 的同步长任务（如 SMTP 测试发信）：放宽执行
// 窗口，但不能顺带放宽请求体，也不能让普通 multipart 路由被非 multipart
// 请求命中。
func TestUploadPolicyAnyBodyLongTask(t *testing.T) {
	const normal = 10
	const urlencoded = "application/x-www-form-urlencoded"
	p, err := NewUploadPolicy(
		UploadRoute{Pattern: "POST /admin/settings", MaxBytes: 100, Timeout: 30 * time.Second},
		UploadRoute{Pattern: "POST /admin/settings/mail/test", Timeout: 30 * time.Second, AnyBody: true},
	)
	if err != nil {
		t.Fatalf("NewUploadPolicy: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/admin/settings/mail/test", strings.NewReader("to=x"))
	req.Header.Set("Content-Type", urlencoded)
	route, ok := p.Match(req)
	if !ok || !route.AnyBody || route.MaxBytes != 0 || route.Timeout != 30*time.Second {
		t.Fatalf("AnyBody route = %+v, ok = %v", route, ok)
	}
	// 普通上传路由必须仍是 multipart 才算命中。
	plain := httptest.NewRequest(http.MethodPost, "/admin/settings", strings.NewReader("x"))
	plain.Header.Set("Content-Type", urlencoded)
	if _, ok := p.Match(plain); ok {
		t.Fatal("普通 multipart 路由被 urlencoded 请求命中")
	}

	// AnyBody 命中时 MaxBody 仍用全局默认上限（10 字节），不能放大。
	var readErr error
	h := MaxBody(normal, p)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
	}))
	big := httptest.NewRequest(http.MethodPost, "/admin/settings/mail/test",
		strings.NewReader(strings.Repeat("x", 50)))
	big.Header.Set("Content-Type", urlencoded)
	h.ServeHTTP(httptest.NewRecorder(), big)
	if readErr == nil {
		t.Fatal("AnyBody 路由意外放宽了请求体上限")
	}
}

// AnyBody 只是扩大 Content-Type 的命中范围；显式 MaxBytes 仍是这条路由的
// 精确上限。JSON + base64 的图片上传必须能设置超过默认 1 MiB 的预算。
func TestUploadPolicyAnyBodyCanSetBodyLimit(t *testing.T) {
	const limit = 100
	p, err := NewUploadPolicy(UploadRoute{
		Pattern: "POST /api/search", AnyBody: true, MaxBytes: limit,
	})
	if err != nil {
		t.Fatalf("NewUploadPolicy: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/search", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	route, ok := p.Match(req)
	if !ok || !route.AnyBody || route.MaxBytes != limit {
		t.Fatalf("route = %+v, ok = %v, want AnyBody with MaxBytes=%d", route, ok, limit)
	}

	read := func(n int) error {
		var readErr error
		h := MaxBody(10, p)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, readErr = io.ReadAll(r.Body)
		}))
		body := httptest.NewRequest(http.MethodPost, "/api/search",
			strings.NewReader(strings.Repeat("x", n)))
		body.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(httptest.NewRecorder(), body)
		return readErr
	}
	if err := read(50); err != nil {
		t.Fatalf("50 bytes within the route limit was rejected: %v", err)
	}
	if err := read(150); err == nil {
		t.Fatal("body over the route limit was accepted")
	}
}

// 长任务路由拿到的是完整的放宽预算，而不是普通表单的短预算；否则
// mail.SMTP.Send 的 ctx.Deadline 仍会在 10 秒把慢 SMTP 判成失败。
func TestRequestTimeoutAnyBodyRouteGetsFullBudget(t *testing.T) {
	const normal, extended = 10 * time.Millisecond, 300 * time.Millisecond
	p, err := NewUploadPolicy(UploadRoute{
		Pattern: "POST /admin/settings/mail/test", Timeout: extended, AnyBody: true,
	})
	if err != nil {
		t.Fatalf("NewUploadPolicy: %v", err)
	}
	var remaining time.Duration
	h := RequestTimeoutWithUpload(normal, extended, p)(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if d, ok := r.Context().Deadline(); ok {
				remaining = time.Until(d)
			}
		}))

	long := httptest.NewRequest(http.MethodPost, "/admin/settings/mail/test", strings.NewReader("to=x"))
	long.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(httptest.NewRecorder(), long)
	if remaining < extended-50*time.Millisecond {
		t.Fatalf("长任务剩余预算 = %s, want ~%s", remaining, extended)
	}

	short := httptest.NewRequest(http.MethodPost, "/other", strings.NewReader("x"))
	short.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(httptest.NewRecorder(), short)
	if remaining > 50*time.Millisecond {
		t.Fatalf("普通请求剩余预算 = %s, want ~%s", remaining, normal)
	}
}

func TestMultipartBodyLimitAddsOverhead(t *testing.T) {
	if got := MultipartBodyLimit(0); got != 0 {
		t.Fatalf("MultipartBodyLimit(0) = %d, want 0", got)
	}
	const file = 15 << 20
	if got := MultipartBodyLimit(file); got != file+MultipartOverhead {
		t.Fatalf("MultipartBodyLimit(%d) = %d", file, got)
	}
}
