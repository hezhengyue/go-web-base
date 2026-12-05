// Package static serves vendored, version-locked front-end assets.
package static

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
)

// HTMXVersion and HTMXSRI pin the vendored htmx build. The file was downloaded
// once, checked against this SRI digest and committed; no runtime network
// access is required.
const (
	HTMXVersion = "2.0.11"
	HTMXSRI     = "sha384-2OatzQy1H+Zd/IIrjr1TcuDGqLXeHhbooAyJY1KdQMKnr4LZ22k31GBLdYKHmVjg"
)

//go:embed htmx.min.js app.css confirm.js dialog.js toast.js submit.js nav.js settings.js menu.js task-progress.js
var FS embed.FS

// 嵌入资源运行期不可变，指纹只需在第一次渲染时算一遍；之后直接查表，
// 避免每个页面都重读文件并重算 6 次 SHA-256。
var (
	assetOnce sync.Once
	assetURLs map[string]string
)

func init() { Asset("app.css") } // 预热，首次请求也不用等 once

// Asset 返回带内容指纹的资源地址，例如 /static/app.css?v=1a2b3c4d5e6f。
//
// 模板里必须用它而不是手写 /static/app.css：静态资源带一天缓存，改了 CSS
// 却不换 URL 的话，用户浏览器会继续用旧样式（本次单选按钮排版错乱就是这么
// 来的）。指纹由文件内容算出，改一次文件地址自动变一次，不需要人工记版本号。
func Asset(name string) string {
	assetOnce.Do(func() {
		assetURLs = make(map[string]string, 8)
		entries, err := FS.ReadDir(".")
		if err != nil {
			return
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			data, err := FS.ReadFile(entry.Name())
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			assetURLs[entry.Name()] = "/static/" + entry.Name() + "?v=" + hex.EncodeToString(sum[:6])
		}
	})
	if url, ok := assetURLs[name]; ok {
		return url
	}
	return "/static/" + name
}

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
