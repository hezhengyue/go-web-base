package config

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const dotEnvName = ".env"

// EnsureDotEnv returns the application-root .env, creating it with safe
// defaults when it does not exist. It never overwrites an existing file.
//
// goRun selects the development default for `go run`; a compiled release gets
// production. An existing file is always left untouched so an operator's
// explicit choice is never silently replaced.
func EnsureDotEnv(appDir string, goRun bool) (string, error) {
	path := filepath.Join(appDir, dotEnvName)
	if st, err := os.Stat(path); err == nil {
		if st.IsDir() {
			return "", fmt.Errorf("%s is a directory, not a configuration file", path)
		}
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("stat %s: %w", path, err)
	}

	appEnv := DefaultAppEnv
	if goRun {
		appEnv = "dev"
	}
	body := fmt.Sprintf(`# 运行环境：dev 开发环境，production 生产环境
# dev + TLS_MODE=false 时允许普通 HTTP Cookie；production 始终要求 Secure Cookie。
APP_ENV=%s

# 监听地址。默认对局域网开放 24443 端口；只允许本机访问可改成 127.0.0.1:24443。
ADDR=%s

# true：程序自动生成自签证书并启用 HTTPS（默认）。
# false：关闭内置 HTTPS，改用普通 HTTP；生产环境应放在 HTTPS 反向代理之后。
TLS_MODE=true
`, appEnv, DefaultAddr)

	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		return "", fmt.Errorf("create %s: %w", path, err)
	}
	return path, nil
}

// loadDotEnv fills unset process variables from one explicit .env file.
// Exported environment variables always win. Unlike the old implementation,
// production does not skip this file: the application directory is the only
// configuration source.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	for key, value := range parseDotEnv(f) {
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("set %s from %s: %w", key, path, err)
		}
	}
	return nil
}

// parseDotEnv reads KEY=VALUE pairs. It tolerates a UTF-8 BOM, CRLF line
// endings, blank lines, whole-line `#` comments, an optional `export` prefix,
// surrounding whitespace and optionally quoted values. Lines without '=' are
// skipped rather than treated as fatal.
func parseDotEnv(r io.Reader) map[string]string {
	out := make(map[string]string)
	sc := bufio.NewScanner(r)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff") // BOM from Windows editors
			first = false
		}
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, raw, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, " \t") {
			continue
		}
		out[key] = cleanValue(strings.TrimSpace(raw))
	}
	return out
}

// cleanValue strips one layer of matching quotes, or a trailing comment.
func cleanValue(v string) string {
	if v == "" {
		return ""
	}
	if q := v[0]; q == '"' || q == '\'' {
		if end := strings.LastIndexByte(v[1:], q); end >= 0 {
			rest := strings.TrimSpace(v[end+2:])
			if rest == "" || strings.HasPrefix(rest, "#") {
				return v[1 : end+1]
			}
		}
		return v
	}
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}
