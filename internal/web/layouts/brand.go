package layouts

import (
	"strings"
	"sync/atomic"
)

// 品牌资源（Logo 与浏览器图标）同样来自系统设置。做法与站点名称一致：
// 进程内缓存一份，启动时装载、设置页保存/上传后刷新，避免把品牌信息
// 串成每个 Handler 的参数。
type brand struct {
	logo    string // data/media/branding 下的文件名
	favicon string
}

var brandValue atomic.Value

func init() { brandValue.Store(brand{}) }

// SetBranding 更新品牌资源；文件名不合法时按「未设置」处理，回退到默认样式。
func SetBranding(logo, favicon string) {
	brandValue.Store(brand{logo: safeBrandName(logo), favicon: safeBrandName(favicon)})
}

// LogoURL 返回导航栏 Logo 的地址；未设置时返回空串。
func LogoURL() string {
	if b := currentBrand(); b.logo != "" {
		return "/branding/" + b.logo
	}
	return ""
}

// FaviconName 返回浏览器图标的文件名；未设置时返回空串（/favicon.ico 用它做跳转）。
func FaviconName() string { return currentBrand().favicon }

// FaviconURL 返回浏览器图标的地址；未设置时返回空串。
func FaviconURL() string {
	if name := FaviconName(); name != "" {
		return "/branding/" + name
	}
	return ""
}

func currentBrand() brand {
	if b, ok := brandValue.Load().(brand); ok {
		return b
	}
	return brand{}
}

// safeBrandName 只放行平铺的小写文件名，挡掉手改数据库塞进来的路径写法。
func safeBrandName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return ""
	}
	return name
}

// siteName 是站点名称的进程内副本。
//
// 站点名称来自数据库（系统设置），但布局在每次渲染时都要用到它，让它变成
// 每个 Handler 的参数会把这一层无谓地串到所有模块。SQLite 模板本来就只能
// 单机单实例运行，因此用一个进程内值即可：启动时装载、保存后刷新。
var siteName atomic.Value

func init() { siteName.Store("GoWeb") }

// SiteName 返回当前站点名称。
func SiteName() string {
	if v, ok := siteName.Load().(string); ok && v != "" {
		return v
	}
	return "GoWeb"
}

// SetSiteName 更新站点名称；空值回退为默认名称，避免导航栏变成空白。
func SetSiteName(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "GoWeb"
	}
	siteName.Store(name)
}
