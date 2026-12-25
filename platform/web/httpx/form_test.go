package httpx

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsMultipartForm(t *testing.T) {
	cases := []struct {
		name   string
		method string
		ctype  string
		want   bool
	}{
		{"plain", http.MethodPost, "multipart/form-data; boundary=x", true},
		{"mixed case media type", http.MethodPost, "MulTiPart/Form-Data; boundary=x", true},
		{"parameters in different order", http.MethodPost, "multipart/form-data; charset=utf-8; boundary=x", true},
		{"urlencoded", http.MethodPost, "application/x-www-form-urlencoded", false},
		{"prefix lookalike", http.MethodPost, "multipart/form-datax; boundary=x", false},
		{"missing", http.MethodPost, "", false},
		{"malformed", http.MethodPost, "multipart/form-data; boundary=", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/upload", nil)
			if tc.ctype != "" {
				r.Header.Set("Content-Type", tc.ctype)
			}
			if got := IsMultipartForm(r); got != tc.want {
				t.Fatalf("IsMultipartForm(%q) = %v, want %v", tc.ctype, got, tc.want)
			}
		})
	}
}

func TestIsMultipartFormNilRequest(t *testing.T) {
	if IsMultipartForm(nil) {
		t.Fatal("nil request must not be multipart")
	}
}
