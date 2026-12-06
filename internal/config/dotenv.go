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
//
// 与安装服务的 preflight 保持同一套边界：.env 必须是应用目录内的普通文件，
// 拒绝符号链接、目录、FIFO 等；新文件用 O_EXCL 创建，避免跟随"刚被换成
// 符号链接"的路径写到目录外。
func EnsureDotEnv(appDir string, goRun bool) (string, error) {
	path := filepath.Join(appDir, dotEnvName)
	if err := checkDotEnvPath(path); err == nil {
		return path, nil
	} else if !os.IsNotExist(err) {
		return "", err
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

	// O_EXCL 是最后一道保险：Lstat 之后路径被替换成符号链接时，创建会失败，
	// 而不是跟着链接写到应用目录之外。
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.WriteString(body); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}

// checkDotEnvPath 校验 .env 的存在形态：不存在返回 os.ErrNotExist；
// 存在时必须是普通文件，不能是符号链接、目录、FIFO 或设备。
func checkDotEnvPath(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err // 包含 os.ErrNotExist
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("拒绝符号链接 %s：配置文件必须是应用目录内的普通文件", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s 不是普通文件", path)
	}
	return nil
}

// loadDotEnv fills unset process variables from one explicit .env file.
// Exported environment variables always win. Unlike the old implementation,
// production does not skip this file: the application directory is the only
// configuration source.
func loadDotEnv(path string) error {
	if err := checkDotEnvPath(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	// Lstat 与 Open 之间路径可能被换成符号链接；用 SameFile 确认打开的
	// 就是刚才检查过的那个普通文件，不是链接目标。
	if st, err := f.Stat(); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	} else if fi, err := os.Lstat(path); err != nil || !os.SameFile(fi, st) {
		return fmt.Errorf("%s 在打开过程中被替换，拒绝读取", path)
	}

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
