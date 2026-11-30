// Package config loads and strictly validates all runtime settings.
// It intentionally does NOT parse a .env file: the process environment is the
// only source of configuration, so behaviour is identical in dev and in a
// container.
package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"goweb/internal/platform/security"
)

// Config is the fully validated application configuration.
type Config struct {
	AppEnv       string
	Addr         string
	DBPath       string
	DBDSN        string
	CookieSecure bool

	SessionTTL      time.Duration
	ConnTimeout     time.Duration
	RequestTimeout  time.Duration
	ShutdownTimeout time.Duration

	RateLimitRPS        float64
	RateLimitBurst      int
	LoginRateLimitRPS   float64
	LoginRateLimitBurst int
	MaxBodyBytes        int64

	AdminInitPassword string
	TrustedOrigins    []string
	TrustedProxyCIDRs []*net.IPNet
}

// Load reads configuration from the process environment and validates it.
func Load() (Config, error) {
	return LoadFrom(os.Getenv)
}

// LoadFrom is Load with an injectable getter, used by the validation tests.
func LoadFrom(get func(string) string) (Config, error) {
	var c Config
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	c.AppEnv = strings.TrimSpace(get("APP_ENV"))
	if c.AppEnv == "" {
		c.AppEnv = "dev"
	}
	switch c.AppEnv {
	case "dev", "staging", "production":
	default:
		add(fmt.Errorf("APP_ENV must be dev, staging or production, got %q", c.AppEnv))
	}

	c.Addr = strings.TrimSpace(get("ADDR"))
	if c.Addr == "" {
		c.Addr = "127.0.0.1:8080"
	}
	if !strings.Contains(c.Addr, ":") {
		add(errors.New("ADDR must be host:port"))
	}

	rawPath := strings.TrimSpace(get("DB_PATH"))
	if rawPath == "" {
		rawPath = "./data/goweb.db"
	}
	abs, err := filepath.Abs(filepath.Clean(rawPath))
	if err != nil {
		add(fmt.Errorf("DB_PATH: %w", err))
	} else {
		c.DBPath = abs
		// url.URL escapes '?' and '#' in the path, so they cannot be parsed as
		// URI query/fragment parameters by the SQLite driver. On Windows the
		// slash form needs a leading '/' to become an absolute file URI.
		slash := filepath.ToSlash(abs)
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		u := &url.URL{Scheme: "file", Path: slash}
		// journal_mode=WAL is set explicitly so runtime behaviour matches the
		// documentation. WAL is only safe on single-node local storage; never
		// place this database on NFS/SMB or share it between instances.
		c.DBDSN = u.String() +
			"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
	}

	c.CookieSecure, err = parseBool(get("COOKIE_SECURE"), false)
	add(err)
	if c.AppEnv == "production" && !c.CookieSecure {
		add(errors.New("COOKIE_SECURE=true is required when APP_ENV=production"))
	}

	ttlHours, e1 := parseInt(get("SESSION_TTL_HOURS"), 12)
	connSecs, e2 := parseInt(get("CONN_TIMEOUT_SECONDS"), 5)
	reqSecs, e3 := parseInt(get("REQUEST_TIMEOUT_SECONDS"), 10)
	shutdownSecs, e4 := parseInt(get("SHUTDOWN_TIMEOUT_SECONDS"), 10)
	for _, e := range []error{e1, e2, e3, e4} {
		// Errors are labelled below so the offending variable is obvious.
		if e != nil {
			add(e)
		}
	}
	c.SessionTTL = time.Duration(ttlHours) * time.Hour
	c.ConnTimeout = time.Duration(connSecs) * time.Second
	c.RequestTimeout = time.Duration(reqSecs) * time.Second
	c.ShutdownTimeout = time.Duration(shutdownSecs) * time.Second
	if ttlHours <= 0 || connSecs <= 0 || reqSecs <= 0 || shutdownSecs <= 0 {
		add(errors.New("session, connection, request and shutdown timeouts must be > 0"))
	}

	c.RateLimitRPS, err = parseFloat(get("RATE_LIMIT_RPS"), 20)
	add(err)
	c.RateLimitBurst, err = parseInt(get("RATE_LIMIT_BURST"), 40)
	add(err)
	c.LoginRateLimitRPS, err = parseFloat(get("LOGIN_RATE_LIMIT_RPS"), 1)
	add(err)
	c.LoginRateLimitBurst, err = parseInt(get("LOGIN_RATE_LIMIT_BURST"), 5)
	add(err)
	c.MaxBodyBytes, err = parseInt64(get("MAX_BODY_BYTES"), 1<<20)
	add(err)
	if math.IsNaN(c.RateLimitRPS) || math.IsInf(c.RateLimitRPS, 0) ||
		math.IsNaN(c.LoginRateLimitRPS) || math.IsInf(c.LoginRateLimitRPS, 0) {
		add(errors.New("rate limits must be finite numbers"))
	}
	if c.RateLimitRPS <= 0 || c.RateLimitBurst <= 0 {
		add(errors.New("RATE_LIMIT_RPS and RATE_LIMIT_BURST must be > 0"))
	}
	if c.LoginRateLimitRPS <= 0 || c.LoginRateLimitBurst <= 0 {
		add(errors.New("LOGIN_RATE_LIMIT_RPS and LOGIN_RATE_LIMIT_BURST must be > 0"))
	}
	if c.MaxBodyBytes <= 0 {
		add(errors.New("MAX_BODY_BYTES must be > 0"))
	}

	c.AdminInitPassword = get("ADMIN_INIT_PASSWORD")
	if err := security.ValidatePasswordStrength(c.AdminInitPassword); err != nil {
		add(fmt.Errorf("ADMIN_INIT_PASSWORD: %w", err))
	}

	// Validate trusted origins with the standard library itself: anything
	// AddTrustedOrigin rejects must abort startup.
	cop := http.NewCrossOriginProtection()
	for _, origin := range splitList(get("TRUSTED_ORIGINS")) {
		if err := cop.AddTrustedOrigin(origin); err != nil {
			add(fmt.Errorf("TRUSTED_ORIGINS %q: %w", origin, err))
			continue
		}
		c.TrustedOrigins = append(c.TrustedOrigins, origin)
	}

	for _, raw := range splitListWithDefault(get("TRUSTED_PROXY_CIDRS"), "127.0.0.1/32,::1/128") {
		_, n, err := net.ParseCIDR(raw)
		if err != nil {
			add(fmt.Errorf("TRUSTED_PROXY_CIDRS %q: %w", raw, err))
			continue
		}
		c.TrustedProxyCIDRs = append(c.TrustedProxyCIDRs, n)
	}

	return c, errors.Join(errs...)
}

// IsTrustedProxy reports whether a direct peer is allowed to supply
// forwarding headers.
func (c Config) IsTrustedProxy(ip net.IP) bool {
	for _, n := range c.TrustedProxyCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func splitList(v string) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func splitListWithDefault(v, def string) []string {
	if strings.TrimSpace(v) == "" {
		v = def
	}
	return splitList(v)
}

func parseBool(v string, def bool) (bool, error) {
	v = strings.TrimSpace(strings.ToLower(v))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def, fmt.Errorf("invalid boolean %q: %w", v, err)
	}
	return b, nil
}

func parseFloat(v string, def float64) (float64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def, fmt.Errorf("invalid float %q: %w", v, err)
	}
	return f, nil
}

func parseInt(v string, def int) (int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return def, nil
	}
	i, err := strconv.Atoi(v)
	if err != nil {
		return def, fmt.Errorf("invalid integer %q: %w", v, err)
	}
	return i, nil
}

func parseInt64(v string, def int64) (int64, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return def, nil
	}
	i, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def, fmt.Errorf("invalid integer %q: %w", v, err)
	}
	return i, nil
}
