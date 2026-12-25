package tests

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/web/middleware"
)

func loopbackOnly(ip net.IP) bool { return ip != nil && ip.IsLoopback() }

func loopbackAndTen(ip net.IP) bool {
	return loopbackOnly(ip) || (ip != nil && strings.HasPrefix(ip.String(), "10."))
}

func TestResolveClientIP(t *testing.T) {
	cases := []struct {
		name, remote, xff, xreal, want string
		trusted                        func(net.IP) bool
	}{
		{"untrusted ignores headers", "192.0.2.10:1234", "203.0.113.9", "203.0.113.8", "192.0.2.10", loopbackOnly},
		{"trusted uses rightmost untrusted", "127.0.0.1:1234", "203.0.113.9, 10.0.0.1", "203.0.113.8", "203.0.113.9", loopbackAndTen},
		{"trusted skips all trusted hops", "127.0.0.1:1234", "203.0.113.9, 127.0.0.1, 10.0.0.2", "", "203.0.113.9", loopbackAndTen},
		{"trusted falls back to X-Real-IP", "127.0.0.1:1234", "127.0.0.1", "198.51.100.7", "198.51.100.7", loopbackOnly},
		{"trusted all trusted uses oldest", "127.0.0.1:1234", "127.0.0.2, 127.0.0.3", "", "127.0.0.2", loopbackOnly},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := middleware.ResolveClientIP(c.remote, c.xff, c.xreal, c.trusted)
			if got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

func TestBoundedLimiterEviction(t *testing.T) {
	l := middleware.NewBoundedLimiter(1000, 1000, 2)
	l.Allow("a")
	l.Allow("b")
	if l.Len() != 2 {
		t.Fatalf("len = %d", l.Len())
	}
	// Touch a so b becomes least-recently-used.
	l.Allow("a")
	l.Allow("c")
	if l.Len() != 2 {
		t.Fatalf("eviction failed, len = %d", l.Len())
	}
	for i := 0; i < 2000; i++ {
		l.Allow("noise-" + string(rune(i)))
	}
	if l.Len() > 2 {
		t.Fatalf("unbounded growth: %d", l.Len())
	}
}

func TestRequestIDValidation(t *testing.T) {
	db, cfg := newDB(t)
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// Default httptest RemoteAddr is not trusted, so the header must be ignored.
	req := httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.Header.Set("X-Request-ID", "external-bad-id")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	generated := rec.Header().Get("X-Request-ID")
	if generated == "" || generated == "external-bad-id" {
		t.Fatalf("untrusted request id was accepted: %q", generated)
	}

	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Request-ID", "trusted_Req-42")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-ID"); got != "trusted_Req-42" {
		t.Fatalf("trusted request id rejected: %q", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/login", nil)
	req.RemoteAddr = "127.0.0.1:1234"
	req.Header.Set("X-Request-ID", strings.Repeat("x", 65))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("X-Request-ID"); got == strings.Repeat("x", 65) {
		t.Fatal("over-long request id accepted")
	}
}
