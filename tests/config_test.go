package tests

import (
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hezhengyue/go-web-base/platform/config"
)

func TestConfigValid(t *testing.T) {
	env := testEnv(t)
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestConfigDefaults(t *testing.T) {
	cfg, err := config.LoadFrom(func(string) string { return "" })
	if err != nil {
		t.Fatalf("empty config rejected: %v", err)
	}
	if cfg.AppEnv != config.DefaultAppEnv {
		t.Fatalf("AppEnv = %q, want %q", cfg.AppEnv, config.DefaultAppEnv)
	}
	if cfg.Addr != config.DefaultAddr {
		t.Fatalf("Addr = %q, want %q", cfg.Addr, config.DefaultAddr)
	}
	if !cfg.TLSMode || !cfg.CookieSecure {
		t.Fatalf("TLSMode=%v CookieSecure=%v, want true/true", cfg.TLSMode, cfg.CookieSecure)
	}
	if cfg.SessionTTL != config.DefaultSessionTTL ||
		cfg.MaxBodyBytes != config.DefaultMaxBodyBytes {
		t.Fatalf("fixed defaults not applied: %+v", cfg)
	}
}

func TestConfigCookieMatrix(t *testing.T) {
	cases := []struct {
		env, tls string
		secure   bool
	}{
		{"dev", "true", true},
		{"dev", "false", false},
		{"production", "true", true},
		{"production", "false", true},
	}
	for _, tc := range cases {
		cfg, err := config.LoadFrom(func(k string) string {
			switch k {
			case "APP_ENV":
				return tc.env
			case "TLS_MODE":
				return tc.tls
			}
			return ""
		})
		if err != nil {
			t.Fatalf("%s/%s rejected: %v", tc.env, tc.tls, err)
		}
		if cfg.CookieSecure != tc.secure {
			t.Fatalf("%s/%s CookieSecure = %v, want %v", tc.env, tc.tls, cfg.CookieSecure, tc.secure)
		}
	}
}

func TestConfigRejectsInvalidValues(t *testing.T) {
	cases := map[string]string{
		"APP_ENV":  "staging",
		"ADDR":     "127.0.0.1:70000",
		"TLS_MODE": "auto",
	}
	for key, value := range cases {
		env := testEnv(t)
		env[key] = value
		if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("invalid %s=%q accepted", key, value)
		}
	}
	for _, addr := range []string{"127.0.0.1", "127.0.0.1:", "127.0.0.1:0", "example.com:24443"} {
		env := testEnv(t)
		env["ADDR"] = addr
		if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("invalid ADDR %q accepted", addr)
		}
	}
}

func TestConfigTrimsAppEnv(t *testing.T) {
	env := testEnv(t)
	env["APP_ENV"] = "  dev  "
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("padded APP_ENV rejected: %v", err)
	}
}

func TestConfigSetAppDirAnchorsStorage(t *testing.T) {
	dir := t.TempDir()
	var cfg config.Config
	cfg.SetAppDir(dir)
	if cfg.DataDir != filepath.Join(dir, "data") {
		t.Fatalf("DataDir = %q", cfg.DataDir)
	}
	if cfg.DBPath != filepath.Join(dir, "data", "db", "goweb.db") {
		t.Fatalf("DBPath = %q", cfg.DBPath)
	}
	if cfg.CertFile != filepath.Join(dir, "data", "certs", "server.crt") {
		t.Fatalf("CertFile = %q", cfg.CertFile)
	}
	if cfg.KeyFile != filepath.Join(dir, "data", "certs", "server.key") {
		t.Fatalf("KeyFile = %q", cfg.KeyFile)
	}
}

func TestConfigDBPathEscapedInURI(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "we#ird")
	var cfg config.Config
	cfg.SetAppDir(dir)
	pathPart := strings.Split(cfg.DBDSN, "?_pragma")[0]
	if !strings.Contains(pathPart, "%23") {
		t.Fatalf("expected escaped # in DSN, got %s", cfg.DBDSN)
	}
}

func TestConfigIgnoresLegacyEnvironment(t *testing.T) {
	env := testEnv(t)
	env["DB_PATH"] = `C:\should\not\be\used.db`
	env["COOKIE_SECURE"] = "false"
	env["ADMIN_INIT_PASSWORD"] = "legacy-password"
	env["SESSION_TTL_HOURS"] = "1"
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DBPath != "" || cfg.DBDSN != "" || cfg.SessionTTL != config.DefaultSessionTTL {
		t.Fatalf("legacy settings leaked: %+v", cfg)
	}
}

// 反向代理部署必须能在不改代码的前提下声明可信 origin 与代理网段，
// 同时保留默认的回环代理白名单。
func TestConfigTrustedOriginsAndProxies(t *testing.T) {
	env := testEnv(t)
	env["TRUSTED_ORIGINS"] = "https://gw.example.com, https://admin.example.com:8443"
	env["TRUSTED_PROXY_CIDRS"] = "10.0.0.0/8, 2001:db8::/32"
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.TrustedOrigins) != 2 || cfg.TrustedOrigins[0] != "https://gw.example.com" {
		t.Fatalf("TrustedOrigins = %v", cfg.TrustedOrigins)
	}
	if err := cfg.ValidateSameOrigin(); err != nil {
		t.Fatalf("ValidateSameOrigin: %v", err)
	}
	for _, tc := range []struct {
		ip   string
		want bool
	}{
		{"127.0.0.1", true}, // 默认回环不能被自定义列表移除
		{"10.1.2.3", true},
		{"2001:db8::1", true},
		{"8.8.8.8", false},
	} {
		if got := cfg.IsTrustedProxy(net.ParseIP(tc.ip)); got != tc.want {
			t.Fatalf("IsTrustedProxy(%s)=%v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestConfigRejectsUnsafeOriginsAndProxies(t *testing.T) {
	for _, raw := range []string{
		"http://gw.example.com",          // 生产环境禁止明文
		"https://gw.example.com/admin",   // 带路径
		"ftp://gw.example.com",           // 非 http(s)
		"https://user:pw@gw.example.com", // 用户信息
		"https://gw.example.com?x=1",     // 查询串
		"gw.example.com",                 // 不是 origin
	} {
		env := testEnv(t)
		env["TRUSTED_ORIGINS"] = raw
		if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("unsafe TRUSTED_ORIGINS %q accepted", raw)
		}
	}
	env := testEnv(t)
	env["TRUSTED_PROXY_CIDRS"] = "not-a-cidr"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
		t.Fatal("invalid TRUSTED_PROXY_CIDRS accepted")
	}
}

func TestConfigAllowsLoopbackHTTPOriginInDev(t *testing.T) {
	env := testEnv(t)
	env["TRUSTED_ORIGINS"] = "http://127.0.0.1:8080"
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("dev loopback origin rejected: %v", err)
	}
	if len(cfg.TrustedOrigins) != 1 {
		t.Fatalf("TrustedOrigins = %v", cfg.TrustedOrigins)
	}
}

// 配置了可信 origin 之后，反向代理改写 Host 的 POST 不能被跨源保护误杀。
func TestTrustedOriginAllowsReverseProxyPOST(t *testing.T) {
	db, cfg := newDB(t)
	cfg.TrustedOrigins = []string{"https://gw.example.com"}
	h, err := buildHandler(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=admin"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://gw.example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	// /login 还有独立的登录令牌校验，可能返回别的 403；这里只关心跨源保护。
	if strings.Contains(rec.Body.String(), "拒绝访问：跨站请求") {
		t.Fatalf("trusted origin POST rejected by cross-origin guard: %d %s", rec.Code, rec.Body.String())
	}

	evil := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("username=admin"))
	evil.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	evil.Header.Set("Origin", "https://evil.example")
	evilRec := httptest.NewRecorder()
	h.ServeHTTP(evilRec, evil)
	if evilRec.Code != http.StatusForbidden || !strings.Contains(evilRec.Body.String(), "拒绝访问：跨站请求") {
		t.Fatalf("hostile origin not rejected after allowlist: %d %s", evilRec.Code, evilRec.Body.String())
	}
}
