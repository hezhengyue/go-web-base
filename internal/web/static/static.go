// Package static serves vendored, version-locked front-end assets.
package static

import (
	"embed"
	"net/http"
	"strings"
)

// HTMXVersion and HTMXSRI pin the vendored htmx build. The file was downloaded
// once, checked against this SRI digest and committed; no runtime network
// access is required.
const (
	HTMXVersion = "2.0.11"
	HTMXSRI     = "sha384-2OatzQy1H+Zd/IIrjr1TcuDGqLXeHhbooAyJY1KdQMKnr4LZ22k31GBLdYKHmVjg"
)

//go:embed htmx.min.js app.css
var FS embed.FS

// Handler serves the embedded assets under /static/. Directory indexes are
// disabled so the embedded file list is never exposed.
func Handler() http.Handler {
	files := http.StripPrefix("/static/", http.FileServer(http.FS(FS)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		// Asset names are version-pinned but carry no content hash, so a
		// one-day cache is long enough to help and short enough to upgrade.
		w.Header().Set("Cache-Control", "public, max-age=86400")
		files.ServeHTTP(w, r)
	})
}
