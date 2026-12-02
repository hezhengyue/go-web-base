package config

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// dotEnvName is the conventional local override file. It lives next to the
// binary, is gitignored, and is read at runtime — never embedded — so editing
// it costs a restart, not a rebuild.
const dotEnvName = ".env"

// loadDotEnv fills the process environment from .env and returns the file it
// used (empty when no file was loaded).
//
// Rules, in priority order:
//   - The real process environment always wins. .env only fills gaps, so a
//     container, a CI runner or a shell that exports variables keeps full
//     control and nothing here can silently override it.
//   - APP_ENV=production in the real environment disables loading entirely, so
//     a forgotten .env file can never leak development settings into
//     production.
//   - A missing or unreadable file is not an error: the process falls back to
//     plain os.Getenv, which is exactly the behaviour described in README.
//
// The file is decoded leniently. A typo in a local convenience file must not
// prevent the server from starting; anything that fails to parse is skipped and
// the strict validation in LoadFrom reports the real problem.
func loadDotEnv() string {
	// 与 LoadFrom 的解析保持一致：带空白的 "production " 也必须被识别为生产，
	// 否则一次手写空格就会让生产环境意外加载 .env。
	if strings.TrimSpace(os.Getenv("APP_ENV")) == "production" {
		return ""
	}
	path, ok := findDotEnv()
	if !ok {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	for key, value := range parseDotEnv(f) {
		if _, exists := os.LookupEnv(key); exists {
			continue // explicit environment wins
		}
		_ = os.Setenv(key, rebasePath(key, value, filepath.Dir(path)))
	}
	return path
}

// rebasePath anchors a relative DB_PATH at the directory holding .env, so a
// relative path means the same thing no matter where the process was started.
// Without this, double-clicking bin/server.exe (working directory bin\) would
// quietly create bin\data\goweb.db instead of the repo-level data\goweb.db.
// Other variables keep their literal value: nothing else is a filesystem path.
func rebasePath(key, value, base string) string {
	if key != "DB_PATH" || value == "" || filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(base, value)
}

// findDotEnv returns the first .env that exists in the search path.
func findDotEnv() (string, bool) {
	for _, dir := range dotEnvDirs() {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, dotEnvName)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// dotEnvDirs lists where .env is searched, nearest first: the executable's
// directory and the working directory, each followed by one parent directory.
//
// Two levels cover the layouts this project actually uses — the repo-root .env
// sitting beside bin/server.exe (double-click starts in bin\), and `go run`
// from a subdirectory — while stopping short of letting a stray file several
// levels up hijack configuration. Duplicates are removed so one candidate is
// never inspected twice.
func dotEnvDirs() []string {
	var roots []string
	if exe, err := os.Executable(); err == nil {
		// go run places the real binary in a temp dir; resolving the path keeps
		// that from producing a misleading search entry.
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		roots = append(roots, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
	}

	seen := make(map[string]bool, len(roots)*2)
	dirs := make([]string, 0, len(roots)*2)
	for _, root := range roots {
		dir := root
		for depth := 0; depth < 2; depth++ {
			if !seen[dir] {
				seen[dir] = true
				dirs = append(dirs, dir)
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break // reached the filesystem root
			}
			dir = parent
		}
	}
	return dirs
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
		// Reject keys that cannot be environment variables instead of exporting
		// them: an accidental `some sentence = x` line should not become one.
		if key == "" || strings.ContainsAny(key, " \t") {
			continue
		}
		out[key] = cleanValue(strings.TrimSpace(raw))
	}
	return out
}

// cleanValue strips one layer of matching quotes, or a trailing comment.
//
// A quoted value keeps '#' verbatim, because passwords legitimately contain
// one. An unquoted value ends at a '#' that is preceded by whitespace, which is
// how `.env.example` documents defaults inline. An unbalanced quote is returned
// unchanged rather than silently truncated in the middle of a secret.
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
