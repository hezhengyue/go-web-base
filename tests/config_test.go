package tests

import (
	"path/filepath"
	"strings"
	"testing"

	"goweb/internal/config"
)

func TestConfigValid(t *testing.T) {
	env := testEnv(t)
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestConfigProductionRequiresSecureCookie(t *testing.T) {
	env := testEnv(t)
	env["APP_ENV"] = "production"
	env["COOKIE_SECURE"] = "false"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil ||
		!strings.Contains(err.Error(), "COOKIE_SECURE") {
		t.Fatalf("expected COOKIE_SECURE error, got %v", err)
	}
	env["COOKIE_SECURE"] = "true"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("production with secure cookie rejected: %v", err)
	}
}

func TestConfigWeakAdminPassword(t *testing.T) {
	for _, pw := range []string{"", "short", "12345678901"} {
		env := testEnv(t)
		env["ADMIN_INIT_PASSWORD"] = pw
		if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("weak password %q accepted", pw)
		}
	}
	env := testEnv(t)
	env["ADMIN_INIT_PASSWORD"] = strings.Repeat("a", 73)
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
		t.Fatal("password above bcrypt 72-byte limit accepted")
	}
}

func TestConfigInvalidRateLimits(t *testing.T) {
	for k, v := range map[string]string{
		"RATE_LIMIT_RPS":         "0",
		"RATE_LIMIT_BURST":       "-1",
		"LOGIN_RATE_LIMIT_RPS":   "NaN",
		"LOGIN_RATE_LIMIT_BURST": "0",
		"MAX_BODY_BYTES":         "0",
	} {
		env := testEnv(t)
		env[k] = v
		if _, err := config.LoadFrom(func(key string) string { return env[key] }); err == nil {
			t.Fatalf("invalid %s=%q accepted", k, v)
		}
	}
}

func TestConfigInvalidTrustedOrigins(t *testing.T) {
	env := testEnv(t)
	env["TRUSTED_ORIGINS"] = "not a url"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
		t.Fatal("invalid TRUSTED_ORIGINS accepted")
	}
	env = testEnv(t)
	env["TRUSTED_ORIGINS"] = "https://example.invalid"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("valid origin rejected: %v", err)
	}
}

func TestConfigInvalidProxyCIDRs(t *testing.T) {
	env := testEnv(t)
	env["TRUSTED_PROXY_CIDRS"] = "10.0.0.1"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
		t.Fatal("invalid CIDR accepted")
	}
}

func TestConfigRequiresExplicitAppEnv(t *testing.T) {
	env := testEnv(t)
	delete(env, "APP_ENV")
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil ||
		!strings.Contains(err.Error(), "APP_ENV") {
		t.Fatalf("missing APP_ENV accepted, err=%v", err)
	}
	env["APP_ENV"] = "  dev  "
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("padded APP_ENV rejected: %v", err)
	}
}

// ADDR 必须是 host:port，端口在 1-65535；旧的 strings.Contains(":") 会把
// "127.0.0.1:"、"127.0.0.1:99999" 这类值放过。
func TestConfigValidatesListenAddress(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "127.0.0.1:", "127.0.0.1:0", "127.0.0.1:70000", ":abc"} {
		env := testEnv(t)
		env["ADDR"] = addr
		if _, err := config.LoadFrom(func(k string) string { return env[k] }); err == nil {
			t.Fatalf("invalid ADDR %q accepted", addr)
		}
	}
	env := testEnv(t)
	env["ADDR"] = "[::1]:18080"
	if _, err := config.LoadFrom(func(k string) string { return env[k] }); err != nil {
		t.Fatalf("valid IPv6 ADDR rejected: %v", err)
	}
}

// 数值参数同时有下界与上界：过大同样启动失败，避免溢出与长时间占资源。
func TestConfigNumericBounds(t *testing.T) {
	for k, v := range map[string]string{
		"SESSION_TTL_HOURS":        "0",
		"CONN_TIMEOUT_SECONDS":     "0",
		"REQUEST_TIMEOUT_SECONDS":  "601",
		"SHUTDOWN_TIMEOUT_SECONDS": "301",
		"RATE_LIMIT_BURST":         "100001",
		"LOGIN_RATE_LIMIT_BURST":   "10001",
		"MAX_BODY_BYTES":           "67108865",
		"RATE_LIMIT_RPS":           "10001",
		"LOGIN_RATE_LIMIT_RPS":     "1001",
	} {
		env := testEnv(t)
		env[k] = v
		if _, err := config.LoadFrom(func(key string) string { return env[key] }); err == nil {
			t.Fatalf("out-of-range %s=%q accepted", k, v)
		}
	}
}

func TestConfigDBPathEscapedInURI(t *testing.T) {
	env := testEnv(t)
	env["DB_PATH"] = filepath.Join(t.TempDir(), "we?ird#name.db")
	cfg, err := config.LoadFrom(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	pathPart := strings.Split(cfg.DBDSN, "?_pragma")[0]
	if strings.Contains(pathPart, "?") && !strings.Contains(pathPart, "%3F") {
		t.Fatalf("path was not escaped: %s", cfg.DBDSN)
	}
	if !strings.Contains(cfg.DBDSN, "%3F") || !strings.Contains(cfg.DBDSN, "%23") {
		t.Fatalf("expected escaped ? and # in DSN, got %s", cfg.DBDSN)
	}
}
