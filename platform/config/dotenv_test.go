package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureDotEnvCreatesAndKeepsExisting(t *testing.T) {
	dir := t.TempDir()
	path, err := EnsureDotEnv(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "APP_ENV=dev") {
		t.Fatalf("dev default missing:\n%s", body)
	}
	if err := os.WriteFile(path, []byte("APP_ENV=production\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureDotEnv(dir, true); err != nil {
		t.Fatal(err)
	}
	body, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "APP_ENV=production\n" {
		t.Fatalf("existing .env was overwritten: %q", body)
	}
}

func TestEnsureDotEnvRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outside.env")
	if err := os.WriteFile(target, []byte("APP_ENV=dev\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".env")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := EnsureDotEnv(dir, true); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("EnsureDotEnv = %v, want symlink rejection", err)
	}
}

func TestEnsureDotEnvRejectsDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, ".env"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureDotEnv(dir, true); err == nil || !strings.Contains(err.Error(), "不是普通文件") {
		t.Fatalf("EnsureDotEnv = %v, want non-regular rejection", err)
	}
}

func TestLoadDotEnvRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outside.env")
	if err := os.WriteFile(target, []byte("LOAD_DOTENV_TEST=hit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, ".env")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	os.Unsetenv("LOAD_DOTENV_TEST")
	defer os.Unsetenv("LOAD_DOTENV_TEST")
	if err := loadDotEnv(link); err == nil || !strings.Contains(err.Error(), "符号链接") {
		t.Fatalf("loadDotEnv = %v, want symlink rejection", err)
	}
	if _, ok := os.LookupEnv("LOAD_DOTENV_TEST"); ok {
		t.Fatal("symlinked .env was still loaded")
	}
}

func TestLoadDotEnvMissingIsNotAnError(t *testing.T) {
	if err := loadDotEnv(filepath.Join(t.TempDir(), ".env")); err != nil {
		t.Fatalf("loadDotEnv missing = %v, want nil", err)
	}
}

func TestParseDotEnv(t *testing.T) {
	t.Parallel()

	const src = "\ufeff# comment line\r\n" +
		"\r\n" +
		"APP_ENV=dev                       # dev | production\r\n" +
		"ADDR = 127.0.0.1:18080 \r\n" +
		"export DB_PATH=./data/goweb.db\r\n" +
		"EMPTY=\r\n" +
		"QUERY=a=b=c\r\n" +
		"QUOTED=\"pass#word with spaces\"\r\n" +
		"SINGLE='literal $value'\r\n" +
		"UNBALANCED=\"oops\r\n" +
		"HASHED=abc#def\r\n" +
		"no equals sign here\r\n" +
		"bad key=x\r\n"

	got := parseDotEnv(strings.NewReader(src))

	want := map[string]string{
		"APP_ENV":    "dev",
		"ADDR":       "127.0.0.1:18080",
		"DB_PATH":    "./data/goweb.db",
		"EMPTY":      "",
		"QUERY":      "a=b=c",
		"QUOTED":     "pass#word with spaces",
		"SINGLE":     "literal $value",
		"UNBALANCED": "\"oops",
		"HASHED":     "abc#def",
	}
	for key, wantVal := range want {
		if gotVal, ok := got[key]; !ok {
			t.Errorf("%s: missing, want %q", key, wantVal)
		} else if gotVal != wantVal {
			t.Errorf("%s: got %q, want %q", key, gotVal, wantVal)
		}
	}
	for _, key := range []string{"no equals sign here", "bad key"} {
		if _, ok := got[key]; ok {
			t.Errorf("%q should have been skipped", key)
		}
	}
}

func TestParseDotEnvInlineCommentNeedsLeadingSpace(t *testing.T) {
	t.Parallel()

	// A '#' glued to the value is data, not a comment: passwords like "a#b" are
	// common and must survive untouched.
	got := parseDotEnv(strings.NewReader("A=a#b\nB=a #b\n"))
	if got["A"] != "a#b" {
		t.Fatalf("A: got %q, want %q", got["A"], "a#b")
	}
	if got["B"] != "a" {
		t.Fatalf("B: got %q, want %q", got["B"], "a")
	}
}

func TestParseDotEnvEmptyInput(t *testing.T) {
	t.Parallel()

	if got := parseDotEnv(strings.NewReader("")); len(got) != 0 {
		t.Fatalf("got %v, want empty map", got)
	}
	if got := parseDotEnv(strings.NewReader("\n\n# only comments\n")); len(got) != 0 {
		t.Fatalf("got %v, want empty map", got)
	}
}
