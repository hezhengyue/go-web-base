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
