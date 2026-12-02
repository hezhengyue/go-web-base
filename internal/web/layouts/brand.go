package layouts

import (
	"strings"
	"sync/atomic"
)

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
