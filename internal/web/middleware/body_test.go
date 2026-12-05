package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestMaxBodyOnlyWidensDeclaredMultipartPosts 覆盖上传限额的分支：
// 登记路径 + POST + multipart 才用专用上限，其余一律用普通上限。
func TestMaxBodyOnlyWidensDeclaredMultipartPosts(t *testing.T) {
	const normal, upload = 10, 100
	var readErr error
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	})
	h := MaxBody(normal, map[string]int64{"/admin/settings": upload})(inner)

	cases := []struct {
		name        string
		method      string
		path        string
		contentType string
		size        int
		wantErr     bool
	}{
		{"declared multipart post within limit", http.MethodPost, "/admin/settings", "multipart/form-data; boundary=x", 50, false},
		{"declared multipart post over own limit", http.MethodPost, "/admin/settings", "multipart/form-data; boundary=x", 150, true},
		{"declared json post keeps normal limit", http.MethodPost, "/admin/settings", "application/json", 50, true},
		{"undeclared multipart keeps normal limit", http.MethodPost, "/other", "multipart/form-data; boundary=x", 50, true},
		{"declared path with GET keeps normal limit", http.MethodGet, "/admin/settings", "multipart/form-data; boundary=x", 50, true},
		{"small body always passes", http.MethodPost, "/other", "application/json", 5, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readErr = nil
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(strings.Repeat("a", tc.size)))
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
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

func TestUploadPathsMatchesMaxBodyKeys(t *testing.T) {
	paths := UploadPaths(map[string]int64{"/admin/settings": 1, "": 2})
	if len(paths) != 1 || paths[0] != "/admin/settings" {
		t.Fatalf("UploadPaths = %v", paths)
	}
}

// TestRequestTimeoutWidensDeclaredUploadPaths 验证超时中间件和 MaxBody 用同一套
// 判定：只有登记路径的 POST + multipart 才拿上传预算，其余按普通预算截断。
func TestRequestTimeoutWidensDeclaredUploadPaths(t *testing.T) {
	const normal, upload = 20 * time.Millisecond, 500 * time.Millisecond
	h := RequestTimeoutWithUpload(normal, upload, "/upload")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(100 * time.Millisecond)
		if r.Context().Err() != nil {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))

	cases := []struct {
		name        string
		method      string
		path        string
		contentType string
		wantStatus  int
	}{
		{"declared multipart post gets upload budget", http.MethodPost, "/upload", "multipart/form-data; boundary=x", http.StatusOK},
		{"declared json post keeps normal budget", http.MethodPost, "/upload", "application/json", http.StatusGatewayTimeout},
		{"undeclared multipart keeps normal budget", http.MethodPost, "/other", "multipart/form-data; boundary=x", http.StatusGatewayTimeout},
		{"declared path with GET keeps normal budget", http.MethodGet, "/upload", "multipart/form-data; boundary=x", http.StatusGatewayTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader("x"))
			req.Header.Set("Content-Type", tc.contentType)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
		})
	}
}
