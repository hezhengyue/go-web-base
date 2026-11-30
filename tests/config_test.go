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
