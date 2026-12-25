// Package config loads the three runtime settings that are allowed to differ
// between installations, and derives every other setting from safe defaults.
//
// Three base values come from the environment / application-root .env:
//
//	APP_ENV    dev | production
//	ADDR       host:port, default 0.0.0.0:24443
//	TLS_MODE   true | false, default true
//
// Two optional, strictly validated values exist for reverse-proxy deployments
// only (both default to empty, i.e. same-origin + loopback-only proxy):
//
//	TRUSTED_ORIGINS      comma-separated origins trusted by CrossOriginProtection
//	TRUSTED_PROXY_CIDRS  comma-separated CIDRs appended to the loopback proxy list
//
// Everything else (database path, session lifetime, body limit, rate limits)
// is fixed in code. That keeps the deployment surface tiny and prevents a
// stale environment variable from silently changing security behaviour.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultAppEnv is used when .env does not exist and the binary is not a
	// `go run` build. A compiled release is a production release unless it is
	// explicitly configured otherwise.
	DefaultAppEnv = "production"

	DefaultAddr    = "0.0.0.0:24443"
	DefaultTLSPort = "24443"

	// Fixed runtime defaults. They are deliberately not configurable through
	// .env: changing them requires a code review and a rebuild.
	DefaultSessionTTL      = 12 * time.Hour
	DefaultConnTimeout     = 5 * time.Second
	DefaultRequestTimeout  = 10 * time.Second
	DefaultShutdownTimeout = 10 * time.Second

	DefaultRateLimitRPS        = 20
	DefaultRateLimitBurst      = 40
	DefaultLoginRateLimitRPS   = 1
	DefaultLoginRateLimitBurst = 5
	DefaultMaxBodyBytes        = 1 << 20 // 1 MiB，普通表单
	// DefaultUploadBodyBytes 供设置页这类"图片 + 表单"的上传路由使用：
	// 两三兆的 Logo 加 multipart 框架，1 MiB 装不下。
	DefaultUploadBodyBytes = 3 << 20
	// DefaultImportBodyBytes 供 CSV 导入路由使用：一万行的人员表通常
	// 在 2–8 MB，留到 32 MiB 足够，又不至于让一次请求吃掉整个进程内存。
	DefaultImportBodyBytes = 32 << 20

	DefaultTrustedProxyCIDRs = "127.0.0.1/32,::1/128"
)

// Config is the fully derived runtime configuration.
type Config struct {
	// AppDir is the directory that owns .env and data/. For a compiled binary
	// it is the directory containing the executable; for `go run` it is the
	// project root (the directory containing go.mod).
	AppDir string

	AppEnv  string
	Addr    string
	TLSMode bool

	// DataDir 是全部运行时状态的唯一根目录，也是权限收紧与挂载检查的
	// 边界。目录约定（新增媒体一律放 media/ 下）：
	//
	//	data/db/goweb.db        数据库（含 WAL/SHM）
	//	data/media/branding/    站点 Logo 与浏览器图标
	//	data/media/uploads/     业务上传的图片等媒体文件（以后按用途新建子目录）
	//	data/logs/              应用日志
	//	data/certs/             TLS 证书
	DataDir string

	DBPath string
	DBDSN  string

	// CertFile and KeyFile live under <AppDir>/data/certs.
	CertFile string
	KeyFile  string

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
	// UploadBodyBytes 是上传类路由（图片、附件）的请求体上限。
	UploadBodyBytes int64
	// ImportBodyBytes 是导入类路由（CSV）的文件/表单内容预算，明显大于上传。
	// multipart 路由登记时还要过 MultipartBodyLimit 预留 1 MiB 报文开销。
	ImportBodyBytes int64

	TrustedOrigins    []string
	TrustedProxyCIDRs []*net.IPNet

	// DotEnvPath is the application-root .env that was loaded or created.
	DotEnvPath string
}

// Load resolves the application directory, ensures .env exists, merges it into
// the process environment, then validates the three public settings.
func Load() (Config, error) {
	appDir, goRun, err := ResolveAppDir()
	if err != nil {
		return Config{}, err
	}
	dotEnvPath, err := EnsureDotEnv(appDir, goRun)
	if err != nil {
		return Config{}, err
	}
	if err := loadDotEnv(dotEnvPath); err != nil {
		return Config{}, err
	}

	c, err := LoadFrom(os.Getenv)
	c.AppDir = appDir
	c.DotEnvPath = dotEnvPath
	c.SetAppDir(appDir)
	return c, err
}

// LoadExisting is the read-only variant for service control commands and
// reset-admin. It must not create .env or any data directory: those commands
// are often run as root and would otherwise leave root-owned files that the
// unprivileged service account can no longer write.
func LoadExisting() (Config, error) {
	appDir, _, err := ResolveAppDir()
	if err != nil {
		return Config{}, err
	}
	dotEnvPath := filepath.Join(appDir, ".env")
	if _, err := os.Stat(dotEnvPath); err != nil {
		return Config{}, fmt.Errorf("应用尚未初始化（缺少 %s），请先执行 service install", dotEnvPath)
	}
	if err := loadDotEnv(dotEnvPath); err != nil {
		return Config{}, err
	}
	c, err := LoadFrom(os.Getenv)
	c.AppDir = appDir
	c.DotEnvPath = dotEnvPath
	c.SetAppDir(appDir)
	return c, err
}

// LoadDefaults resolves only the application directory and uses built-in
// defaults, without reading or creating .env. status/stop/uninstall only need
// the service name and executable path; they must still work after .env was
// deleted or corrupted so an old service can always be inspected or removed.
func LoadDefaults() (Config, error) {
	appDir, _, err := ResolveAppDir()
	if err != nil {
		return Config{}, err
	}
	c, err := LoadFrom(func(string) string { return "" })
	c.AppDir = appDir
	c.SetAppDir(appDir)
	return c, err
}

// LoadFrom validates settings from an injectable getter. It is used by tests
// and by Load. It does not touch the filesystem and leaves AppDir/DBPath empty;
// the caller must call SetAppDir when it needs storage paths.
func LoadFrom(get func(string) string) (Config, error) {
	var c Config
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	c.AppEnv = strings.ToLower(strings.TrimSpace(get("APP_ENV")))
	if c.AppEnv == "" {
		c.AppEnv = DefaultAppEnv
	}
	switch c.AppEnv {
	case "dev", "production":
	default:
		add(fmt.Errorf("APP_ENV must be dev or production, got %q", c.AppEnv))
	}

	c.Addr = strings.TrimSpace(get("ADDR"))
	if c.Addr == "" {
		c.Addr = DefaultAddr
	}
	if host, port, err := net.SplitHostPort(c.Addr); err != nil {
		add(fmt.Errorf("ADDR must be host:port, got %q: %w", c.Addr, err))
	} else {
		if host != "" && net.ParseIP(host) == nil {
			add(fmt.Errorf("ADDR host must be an IP address, got %q", host))
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			add(fmt.Errorf("ADDR port must be 1-65535, got %q", port))
		}
	}

	tlsRaw := strings.ToLower(strings.TrimSpace(get("TLS_MODE")))
	if tlsRaw == "" {
		c.TLSMode = true
	} else {
		switch tlsRaw {
		case "true":
			c.TLSMode = true
		case "false":
			c.TLSMode = false
		default:
			add(fmt.Errorf("TLS_MODE must be true or false, got %q", tlsRaw))
		}
	}

	// Cookie security matrix. The only case where APP_ENV changes the result is
	// TLS_MODE=false: dev may use a plain HTTP cookie, production must keep
	// Secure=true and therefore requires an HTTPS reverse proxy.
	switch {
	case c.AppEnv == "production" && !c.TLSMode:
		c.CookieSecure = true
	case c.TLSMode:
		c.CookieSecure = true
	default:
		c.CookieSecure = false
	}

	c.SessionTTL = DefaultSessionTTL
	c.ConnTimeout = DefaultConnTimeout
	c.RequestTimeout = DefaultRequestTimeout
	c.ShutdownTimeout = DefaultShutdownTimeout
	c.RateLimitRPS = DefaultRateLimitRPS
	c.RateLimitBurst = DefaultRateLimitBurst
	c.LoginRateLimitRPS = DefaultLoginRateLimitRPS
	c.LoginRateLimitBurst = DefaultLoginRateLimitBurst
	c.MaxBodyBytes = DefaultMaxBodyBytes
	c.UploadBodyBytes = DefaultUploadBodyBytes
	c.ImportBodyBytes = DefaultImportBodyBytes
	// Same-origin deployment remains the default. A reverse proxy that rewrites
	// Host (or terminates TLS on another machine) must be declared explicitly;
	// an unvalidated value here would silently disable CSRF origin checking.
	for _, raw := range splitList(get("TRUSTED_ORIGINS")) {
		origin, err := normalizeTrustedOrigin(raw, c.AppEnv)
		if err != nil {
			add(fmt.Errorf("TRUSTED_ORIGINS %q: %w", raw, err))
			continue
		}
		c.TrustedOrigins = append(c.TrustedOrigins, origin)
	}
	// Loopback peers are always trusted for forwarding headers. The optional
	// list only appends peer ranges; it can never remove the safe default.
	for _, raw := range append(splitList(DefaultTrustedProxyCIDRs), splitList(get("TRUSTED_PROXY_CIDRS"))...) {
		_, n, err := net.ParseCIDR(raw)
		if err != nil {
			add(fmt.Errorf("trusted proxy CIDR %q: %w", raw, err))
			continue
		}
		c.TrustedProxyCIDRs = append(c.TrustedProxyCIDRs, n)
	}

	return c, errors.Join(errs...)
}

// normalizeTrustedOrigin keeps the origin allowlist from becoming a CSRF
// bypass: only a bare https://host[:port] is accepted. Plain http is allowed
// solely for loopback development, and the final check is delegated to the same
// CrossOriginProtection implementation used at runtime. The returned string is
// the normalized origin actually added to that implementation.
func normalizeTrustedOrigin(raw, appEnv string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("必须是完整 origin（https://host[:port]），不能带路径、查询、片段或用户信息")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", fmt.Errorf("scheme 只能是 http 或 https，得到 %q", u.Scheme)
	}
	host := u.Hostname()
	if u.Scheme == "http" && !(appEnv == "dev" && isLoopbackHost(host)) {
		return "", errors.New("生产环境或非回环地址必须使用 https")
	}
	cop := http.NewCrossOriginProtection()
	if err := cop.AddTrustedOrigin(u.String()); err != nil {
		return "", err
	}
	return u.String(), nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// SetAppDir anchors every storage path at the application directory.
// 备份时只需打包 data/；升级时只替换可执行文件，.env 与 data/ 原地不动。
func (c *Config) SetAppDir(dir string) {
	c.AppDir = dir
	c.DataDir = filepath.Join(dir, "data")
	c.DBPath = filepath.Join(c.DataDir, "db", "goweb.db")
	c.DBDSN = SQLiteDSN(c.DBPath)
	c.CertFile = filepath.Join(c.DataDir, "certs", "server.crt")
	c.KeyFile = filepath.Join(c.DataDir, "certs", "server.key")
}

// SQLiteDSN builds a file: URI with escaped path characters and the pragmas
// used by every installation. WAL is safe only on local storage; never place
// data/db/goweb.db on NFS/SMB or share it between instances.
func SQLiteDSN(path string) string {
	abs, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		abs = filepath.Clean(path)
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := &url.URL{Scheme: "file", Path: slash}
	return u.String() +
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
}

// ResolveAppDir returns the directory that owns .env and data/.
//
// Installed binary: the real executable directory (after resolving symlinks),
// never the process working directory. `go run`: the project root, detected by
// a temp go-build executable plus a go.mod in the working directory.
func ResolveAppDir() (dir string, goRun bool, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", false, fmt.Errorf("resolve executable: %w", err)
	}
	if resolved, e := filepath.EvalSymlinks(exe); e == nil {
		exe = resolved
	}
	exe = filepath.Clean(exe)

	if isGoBuildPath(exe) {
		if wd, e := os.Getwd(); e == nil {
			if _, statErr := os.Stat(filepath.Join(wd, "go.mod")); statErr == nil {
				return wd, true, nil
			}
		}
	}
	return filepath.Dir(exe), false, nil
}

func isGoBuildPath(exe string) bool {
	p := strings.ToLower(filepath.ToSlash(exe))
	return strings.Contains(p, "/go-build") || strings.Contains(p, "\\go-build")
}

// IsProduction reports whether the process is in production mode.
func (c Config) IsProduction() bool { return c.AppEnv == "production" }

// IsTrustedProxy reports whether a direct peer is allowed to supply forwarding
// headers.
func (c Config) IsTrustedProxy(ip net.IP) bool {
	for _, n := range c.TrustedProxyCIDRs {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// CookieNamePrefix keeps __Host- protection only when the cookie is Secure.
func (c Config) CookieNamePrefix() string {
	if c.CookieSecure {
		return "__Host-"
	}
	return ""
}

// ValidateSameOrigin is a small guard used by tests and startup diagnostics.
func (c Config) ValidateSameOrigin() error {
	cop := http.NewCrossOriginProtection()
	for _, origin := range c.TrustedOrigins {
		if err := cop.AddTrustedOrigin(origin); err != nil {
			return err
		}
	}
	return nil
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
