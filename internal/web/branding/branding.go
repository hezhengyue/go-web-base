// Package branding 保存管理员上传的站点 Logo 与浏览器图标（favicon）。
//
// 文件落在 <应用目录>/data/media/branding，数据库里只存文件名，通过
// /branding/ 只读路径对外提供。这样备份数据库之外，把 data 目录一起打包
// 即可带走品牌资源；也避免把二进制塞进 app_settings 表里拖慢每次设置读取。
// data/media 是全部媒体文件的根，新增类型按用途建子目录。
package branding

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/platform/safepath"
)

// 单文件上限：Logo 2 MiB、图标 512 KiB。再大的图片对导航栏没有意义，
// 也会让每次页面加载都变慢。
const (
	MaxLogoBytes = 2 << 20
	MaxIconBytes = 512 << 10
)

// 文件类型白名单：后缀决定 Content-Type，所以只接受这里登记的类型。
var contentTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".ico":  "image/vnd.microsoft.icon",
}

// namePattern 只允许小写字母、数字、点、下划线和短横线，且必须以字母或数字
// 开头。所有文件名都是程序生成的，这条规则同时挡住手改数据库塞进来的
// 路径穿越写法。
var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,80}$`)

// Dir 返回品牌资源目录。媒体文件统一放在 data/media/ 下，以后新增的图片
// 类型（例如人员照片）按用途建子目录，不要再散落到 data/ 根。
func Dir(appDir string) string { return filepath.Join(appDir, "data", "media", "branding") }

// ValidName 判断文件名是否可以安全地拼接进目录、并对外提供下载。
func ValidName(name string) bool {
	if !namePattern.MatchString(name) || strings.Contains(name, "..") {
		return false
	}
	_, ok := contentTypes[strings.ToLower(filepath.Ext(name))]
	return ok
}

// ContentType 返回文件对应的 MIME 类型；不认识的类型返回空串。
func ContentType(name string) string {
	return contentTypes[strings.ToLower(filepath.Ext(name))]
}

// NormalizeExt 把用户上传文件的后缀收敛成白名单里的写法，并给 .jpeg 存成
// .jpg（两者 MIME 相同，统一后缀便于排障）。返回空串表示不支持该类型。
// SVG 仍保留在 contentTypes 里用于兼容已有文件，但不再接受新上传。
func NormalizeExt(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == ".jpeg" {
		return ".jpg"
	}
	if ext == ".svg" {
		return ""
	}
	if _, ok := contentTypes[ext]; ok {
		return ext
	}
	return ""
}

// Save 把文件写进品牌目录，返回生成的稳定文件名。
// prefix 由调用方固定传 "logo" 或 "favicon"，随机后缀保证替换后地址会变，
// 浏览器不会继续显示旧图。
func Save(dir, prefix, ext string, data []byte) (string, error) {
	if _, ok := contentTypes[ext]; !ok {
		return "", fmt.Errorf("unsupported image type %q", ext)
	}
	// 整条路径逐级检查：data/media 被换成链接时，图片会落到预期之外的位置。
	// 返回的规范化路径用于 MkdirAll 与写入，检查与操作保持同一个路径。
	cleanDir, err := safepath.Dir(dir, "品牌目录")
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return "", fmt.Errorf("create branding dir: %w", err)
	}
	// 文件名是随机的，但仍然用 O_EXCL 独占创建：碰撞时换一个名字，
	// 绝不覆盖已有图片。
	for attempt := 0; attempt < maxNameAttempts; attempt++ {
		name := fmt.Sprintf("%s-%s%s", prefix, randomHex(8), ext)
		err := saveFile(cleanDir, name, data)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return name, nil
	}
	return "", fmt.Errorf("generate unique branding file name after %d attempts", maxNameAttempts)
}

// maxNameAttempts 是随机文件名碰撞时的重试次数。8 字节随机后缀实际上不会
// 撞上，这里只是保证逻辑上不会覆盖别人。
const maxNameAttempts = 5

// saveFile 用 O_EXCL 写入一个品牌文件。写入或关闭失败时删掉半成品，
// 避免留下一个打不开的图片文件。
func saveFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	f, err := safepath.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644, "品牌图片")
	if err != nil {
		return err
	}
	if _, err := writeAll(f, data); err != nil {
		f.Close()
		os.Remove(path)
		return fmt.Errorf("write branding file: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return fmt.Errorf("write branding file: %w", err)
	}
	return nil
}

// writeAll 只是 f.Write 的间接引用，方便测试模拟磁盘写满。
var writeAll = func(f *os.File, p []byte) (int, error) { return f.Write(p) }

// Remove 删除一个品牌文件；名字不合法或文件不存在都当作已完成。
func Remove(dir, name string) {
	if !ValidName(name) {
		return
	}
	cleanDir, err := safepath.Dir(dir, "品牌目录")
	if err != nil {
		return
	}
	_ = os.Remove(filepath.Join(cleanDir, name))
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand 失败时退回时间戳，文件名不需要密码学强度。
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// Handler 以只读方式提供 /branding/<文件名>。目录索引、子目录和路径穿越
// 一律 404：品牌文件是平铺的，没有任何理由允许更深的结构。
func Handler(dir string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/branding/")
		if name == "" || strings.Contains(name, "/") || !ValidName(name) {
			http.NotFound(w, r)
			return
		}
		path := filepath.Join(dir, name)
		// 只读也不能跟随链接：文件名来自 URL，链接会把 data/ 之外的文件
		// 通过 /branding/ 暴露出去。
		f, err := safepath.OpenFile(path, os.O_RDONLY, 0, "品牌文件")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		// 文件名带随机后缀，替换必然换地址，可以放心长缓存。
		w.Header().Set("Content-Type", ContentType(name))
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// 直接打开 SVG 时不执行任何脚本/外部资源，只是展示图片。
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		http.ServeContent(w, r, name, info.ModTime(), f)
	})
}
