// Package static serves vendored, version-locked front-end assets.
package static

import (
	"embed"
	"net/http"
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

// Handler serves the embedded assets under /static/.
func Handler() http.Handler {
	return http.StripPrefix("/static/", http.FileServer(http.FS(FS)))
}
