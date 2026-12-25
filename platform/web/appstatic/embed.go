// Package appstatic serves go-web-base's project-specific assets under
// /app-static/. Public webui assets are never served from here.
package appstatic

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/hezhengyue/go-web-base/webui/assets"
)

//go:embed settings.js settings.css
var FS embed.FS

func digest(name string) string {
	data, err := FS.ReadFile(name)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:6])
}

// Asset returns a project-owned asset URL with a content fingerprint.
func Asset(name string) string {
	clean := path.Clean(name)
	if clean != name || strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
		return ""
	}
	if info, err := fs.Stat(FS, clean); err != nil || info.IsDir() {
		return ""
	}
	return "/app-static/" + clean + "?v=" + digest(clean)
}

// Styles returns the project-owned stylesheet (Base 专属的 settings/品牌/头像
// 布局)，通过 ShellProps.ExtraStyles 在公共 app.css / components.css 之后加载。
// 这些样式是 Base 业务页面自己的，不作为公共 UI 提供给其他项目。
func Styles() []assets.Style {
	if href := Asset("settings.css"); href != "" {
		return []assets.Style{{Href: href}}
	}
	return nil
}

func Scripts() []assets.Script {
	if src := Asset("settings.js"); src != "" {
		return []assets.Script{{Src: src}}
	}
	return nil
}

func Handler() http.Handler {
	files := http.FileServer(http.FS(FS))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		const prefix = "/app-static/"
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		if !strings.HasPrefix(r.URL.Path, prefix) || rel == "" || strings.HasSuffix(rel, "/") ||
			strings.Contains(rel, "\\") || strings.Contains(rel, "..") || path.Clean(rel) != rel {
			http.NotFound(w, r)
			return
		}
		info, err := fs.Stat(FS, rel)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		if ext := path.Ext(rel); ext != "" {
			if typ := mime.TypeByExtension(ext); typ != "" {
				w.Header().Set("Content-Type", typ)
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.URL.Query().Get("v") == digest(rel) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + rel
		files.ServeHTTP(w, r2)
	})
}
