package static

import (
	"crypto/sha512"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTMXIntegrityMatchesEmbeddedFile(t *testing.T) {
	data, err := FS.ReadFile("vendor/htmx.min.js")
	if err != nil {
		t.Fatalf("read embedded htmx: %v", err)
	}
	sum := sha512.Sum384(data)
	want := "sha384-" + base64.StdEncoding.EncodeToString(sum[:])
	if HTMXSRI != want {
		t.Fatalf("HTMXSRI mismatch: got %q want %q", HTMXSRI, want)
	}
	if !strings.Contains(string(data), HTMXVersion) {
		t.Fatalf("embedded htmx does not contain version %q", HTMXVersion)
	}
}

func TestCleanNameAndAsset(t *testing.T) {
	valid := []string{"css/app.css", "css/components.css", "js/batch-select.js", "vendor/htmx.min.js"}
	for _, name := range valid {
		if got := Asset(name); !strings.HasPrefix(got, "/webui/static/"+name+"?v=") {
			t.Errorf("Asset(%q) = %q, want fingerprinted public URL", name, got)
		}
		clean, ok := CleanName(name)
		if !ok || clean != name {
			t.Errorf("CleanName(%q) = %q,%v", name, clean, ok)
		}
	}

	invalid := []string{
		"", ".", "..", "/css/app.css", "../go.mod", "css/../js/toast.js",
		"css\\app.css", "css/app.css?x=1", "css/app.css#frag", "css/missing.css",
	}
	for _, name := range invalid {
		if got := Asset(name); got != "" {
			t.Errorf("Asset(%q) = %q, want empty", name, got)
		}
	}
	for _, name := range []string{"", ".", "..", "/css/app.css", "../go.mod", "css/../js/toast.js", "css\\app.css", "css/app.css?x=1"} {
		if _, ok := CleanName(name); ok {
			t.Errorf("CleanName(%q) accepted unsafe name", name)
		}
	}
}

func TestStylesAndScriptsOrderAndFingerprints(t *testing.T) {
	styles := Styles()
	if len(styles) != 2 {
		t.Fatalf("Styles() returned %d entries", len(styles))
	}
	wantStyle := []string{"app.css", "components.css"}
	for i, s := range styles {
		if !strings.Contains(s.Href, wantStyle[i]) || !strings.Contains(s.Href, "?v=") {
			t.Errorf("style[%d] = %q", i, s.Href)
		}
	}
	scripts := Scripts()
	wantScript := []string{"confirm.js", "dialog.js", "toast.js", "submit.js", "batch-select.js", "task-progress.js"}
	seen := map[string]bool{}
	for _, s := range scripts {
		if !strings.Contains(s.Src, "?v=") {
			t.Errorf("script without fingerprint: %q", s.Src)
		}
		if seen[s.Src] {
			t.Errorf("duplicate script: %q", s.Src)
		}
		seen[s.Src] = true
	}
	joined := ""
	for _, s := range scripts {
		joined += " " + s.Src
	}
	for _, name := range wantScript {
		if !strings.Contains(joined, name) {
			t.Errorf("Scripts() missing %s", name)
		}
	}
}

func TestHandlerServesOnlyEmbeddedAssets(t *testing.T) {
	h := Handler()

	url := Asset("css/components.css")
	req := httptest.NewRequest(http.MethodGet, url, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("fingerprinted asset status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("matching ?v cache = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("nosniff header = %q", got)
	}
	if !strings.Contains(rec.Body.String(), ".ui-batch") {
		t.Errorf("components.css body missing expected content")
	}

	req = httptest.NewRequest(http.MethodGet, "/webui/static/css/components.css", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("unversioned asset: status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	req = httptest.NewRequest(http.MethodGet, "/webui/static/css/components.css?v=wrong", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("wrong version: status=%d cache=%q", rec.Code, rec.Header().Get("Cache-Control"))
	}

	rejects := []struct {
		method string
		path   string
		code   int
	}{
		{http.MethodPost, "/webui/static/css/components.css", http.StatusMethodNotAllowed},
		{http.MethodGet, "/webui/static/", http.StatusNotFound},
		{http.MethodGet, "/webui/static/css/", http.StatusNotFound},
		{http.MethodGet, "/webui/static/css/missing.css", http.StatusNotFound},
		{http.MethodGet, "/webui/static/../go.mod", http.StatusNotFound},
		{http.MethodGet, "/webui/static/css/../../go.mod", http.StatusNotFound},
		{http.MethodGet, "/webui/static/css\\app.css", http.StatusNotFound},
		{http.MethodGet, "/static/css/components.css", http.StatusNotFound},
	}
	for _, tc := range rejects {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
	}
}

func TestEmbeddedFilesPresent(t *testing.T) {
	for _, name := range []string{"css/app.css", "css/components.css", "js/batch-select.js", "vendor/htmx.min.js"} {
		if _, err := fs.Stat(FS, name); err != nil {
			t.Errorf("embedded file missing %s: %v", name, err)
		}
	}
}
