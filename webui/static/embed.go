// Package static embeds and serves the public webui CSS, JavaScript and the
// pinned htmx build. Public resources are always exposed under
// /webui/static/; project-specific resources belong under /app-static/.
package static

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"

	"github.com/hezhengyue/go-web-base/webui/assets"
)

// HTMXVersion and HTMXSRI are pinned to the embedded vendor/htmx.min.js file.
// TestHTMXIntegrity verifies both the version token inside the file and the
// SHA-384 digest at test time.
const (
	HTMXVersion = "2.0.11"
	HTMXSRI     = "sha384-2OatzQy1H+Zd/IIrjr1TcuDGqLXeHhbooAyJY1KdQMKnr4LZ22k31GBLdYKHmVjg"
)

//go:embed css/*.css js/*.js vendor/htmx.min.js
var FS embed.FS

var (
	assetOnce sync.Once
	assetMeta map[string]assetInfo
)

type assetInfo struct {
	url    string
	digest string
}

func init() { assetOnce.Do(loadAssets) }

func loadAssets() {
	assetMeta = make(map[string]assetInfo, 16)
	_ = fs.WalkDir(FS, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, err := FS.ReadFile(name)
		if err != nil {
			return nil
		}
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:6])
		assetMeta[name] = assetInfo{
			url:    "/webui/static/" + name + "?v=" + digest,
			digest: digest,
		}
		return nil
	})
}

// CleanName validates a resource name and returns its canonical slash path.
// Empty names, absolute paths, backslashes, parent traversal, query strings
// and fragment characters are rejected.
func CleanName(name string) (string, bool) {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") ||
		strings.ContainsAny(name, "?#") || strings.ContainsRune(name, 0) {
		return "", false
	}
	clean := path.Clean(name)
	if clean != name || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

// Asset returns the public URL with a content fingerprint, for example
// /webui/static/css/components.css?v=6f1a2b3c4d5e. It returns an empty string
// for invalid or non-embedded names.
func Asset(name string) string {
	assetOnce.Do(loadAssets)
	clean, ok := CleanName(name)
	if !ok {
		return ""
	}
	if info, ok := assetMeta[clean]; ok {
		return info.url
	}
	return ""
}

// Styles returns the public stylesheets in their required cascade order.
func Styles() []assets.Style {
	names := []string{
		"css/app.css",
		"css/components.css",
	}
	out := make([]assets.Style, 0, len(names))
	for _, name := range names {
		if href := Asset(name); href != "" {
			out = append(out, assets.Style{Href: href})
		}
	}
	return out
}

// Scripts returns the public behavior scripts in load order. confirm.js must
// precede submit.js so cancelled confirmations do not enter a loading state.
func Scripts() []assets.Script {
	names := []string{
		"js/confirm.js",
		"js/dialog.js",
		"js/toast.js",
		"js/submit.js",
		"js/nav.js",
		"js/menu.js",
		"js/popover.js",
		"js/pagesize.js",
		"js/list-filter.js",
		"js/batch-select.js",
		"js/task-progress.js",
	}
	out := make([]assets.Script, 0, len(names))
	for _, name := range names {
		if src := Asset(name); src != "" {
			out = append(out, assets.Script{Src: src})
		}
	}
	return out
}

// Handler serves only files that are physically present in the embedded FS
// under /webui/static/. Directory requests and traversal attempts return 404.
// A matching ?v=<content hash> receives a long immutable cache; all other
// requests are revalidated so renamed assets are picked up immediately.
func Handler() http.Handler {
	files := http.FileServer(http.FS(FS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		const prefix = "/webui/static/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		clean, ok := CleanName(rel)
		if !ok || strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		info, err := fs.Stat(FS, clean)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		assetOnce.Do(loadAssets)
		meta, known := assetMeta[clean]
		if !known {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if ext := path.Ext(clean); ext != "" {
			if typ := mime.TypeByExtension(ext); typ != "" {
				w.Header().Set("Content-Type", typ)
			}
		}
		if r.URL.Query().Get("v") == meta.digest {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + clean
		files.ServeHTTP(w, r2)
	})
}
