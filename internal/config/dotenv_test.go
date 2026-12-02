package config

import (
	"strings"
	"testing"
)

func TestParseDotEnv(t *testing.T) {
	t.Parallel()

	const src = "\ufeff# comment line\r\n" +
		"\r\n" +
		"APP_ENV=dev                       # dev | staging | production\r\n" +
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
