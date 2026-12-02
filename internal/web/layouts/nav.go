package layouts

import (
	"strings"

	"goweb/internal/platform/session"
)

// 一级导航的两个分组。main 是业务区，admin 是系统内置模块。
const (
	GroupMain  = "main"
	GroupAdmin = "admin"
)

// NavItem 是一级导航项的声明式定义。
//
// 新项目扩展业务时只需要在 navItems 里加一行、在 app.go 挂上路由，不必改动
// layout.templ。Permission 为空表示所有已登录用户都能看到。
type NavItem struct {
	Label      string // 中文文案
	Href       string // 目标路径
	Permission string // 需要的权限点，空串表示不校验
	AdminOnly  bool   // 仅超级管理员可见（用于角色与权限这类系统安全配置）
	Group      string // GroupMain 或 GroupAdmin
}

// navItems 是全局导航表。顺序即渲染顺序。
var navItems = []NavItem{
	// ↓↓↓ 新项目的业务模块加在这里，例如：
	// {Label: "项目管理", Href: "/projects", Permission: "projects:read", Group: GroupMain},

	{Label: "用户管理", Href: "/admin/users", Permission: "users:read", Group: GroupAdmin},
	{Label: "角色与权限", Href: "/admin/roles", AdminOnly: true, Group: GroupAdmin},
	{Label: "审计日志", Href: "/admin/audit", Permission: "audit:read", Group: GroupAdmin},
	{Label: "系统设置", Href: "/admin/settings", Permission: "settings:read", Group: GroupAdmin},
}

// NavGroup 是渲染用的一组导航：标题 + 过滤后的可见项。
type NavGroup struct {
	Key   string
	Label string
	Items []NavItem
}

// Visible 报告该分组是否有可渲染的项；空组不应渲染分隔线或标题。
func (g NavGroup) Visible() bool { return len(g.Items) > 0 }

// NavGroups 按分组返回当前用户可见的导航。过滤依据是会话里的权限快照，
// 与路由守卫使用的是同一份数据，因此不会出现"菜单可见但点进去 403"。
func NavGroups(s session.SessionInfo) []NavGroup {
	groups := []NavGroup{
		{Key: GroupMain, Label: "业务"},
		{Key: GroupAdmin, Label: "系统管理"},
	}
	index := make(map[string]int, len(groups))
	for i, g := range groups {
		index[g.Key] = i
	}
	for _, item := range navItems {
		if item.AdminOnly && !s.IsAdmin() {
			continue
		}
		if item.Permission != "" && !s.HasPermission(item.Permission) {
			continue
		}
		i, ok := index[item.Group]
		if !ok {
			continue // 未知分组直接忽略，避免一个笔误渲染出空标签
		}
		groups[i].Items = append(groups[i].Items, item)
	}
	return groups
}

// HasMainNav 报告业务分组是否有可见项。没有业务菜单时不渲染分组分隔线，
// 否则导航会以一个孤立竖线开头。
func HasMainNav(s session.SessionInfo) bool {
	for _, g := range NavGroups(s) {
		if g.Key == GroupMain && g.Visible() {
			return true
		}
	}
	return false
}

// IsActive 报告当前路径是否命中导航项，用于高亮。
//
// 采用路径段前缀匹配，所以 /admin/users 在 /admin/users/3/roles 上也保持高亮；
// 但 /admin/user 不会误命中 /admin/users。
func IsActive(current, href string) bool {
	if href == "" || current == "" {
		return false
	}
	if current == href {
		return true
	}
	base := strings.TrimSuffix(href, "/")
	return strings.HasPrefix(current, base+"/")
}
