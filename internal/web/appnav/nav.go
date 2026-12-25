// Package appnav describes go-web-base's navigation and converts it into the
// generic public NavGroup shape consumed by webui/layouts.Shell.
package appnav

import (
	"github.com/your-org/go-web-base/internal/platform/session"
	weblayout "github.com/your-org/go-web-base/webui/layouts"
)

const (
	GroupMain  = "main"
	GroupAdmin = "admin"
)

type NavItem struct {
	Label      string
	Href       string
	Permission string
	AdminOnly  bool
	Group      string
}

var navItems = []NavItem{
	{Label: "用户管理", Href: "/admin/users", Permission: "users:read", Group: GroupAdmin},
	{Label: "角色与权限", Href: "/admin/roles", AdminOnly: true, Group: GroupAdmin},
	{Label: "审计日志", Href: "/admin/audit", Permission: "audit:read", Group: GroupAdmin},
	{Label: "系统设置", Href: "/admin/settings", Permission: "settings:read", Group: GroupAdmin},
	{Label: "备份", Href: "/admin/backups", AdminOnly: true, Group: GroupAdmin},
	{Label: "任务中心", Href: "/admin/tasks", Group: GroupAdmin},
}

type group struct {
	key     string
	label   string
	items   []NavItem
	hasMain bool
}

// Groups filters the declarative navigation table by the session's permission
// snapshot and returns only the generic shell types.
func Groups(s session.SessionInfo) []weblayout.NavGroup {
	groups := []group{
		{key: GroupMain, label: "业务"},
		{key: GroupAdmin, label: "系统管理"},
	}
	index := make(map[string]int, len(groups))
	for i, g := range groups {
		index[g.key] = i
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
			continue
		}
		groups[i].items = append(groups[i].items, item)
		if item.Group == GroupMain {
			groups[i].hasMain = true
		}
	}
	out := make([]weblayout.NavGroup, 0, len(groups))
	mainVisible := len(groups[0].items) > 0
	for _, g := range groups {
		if len(g.items) == 0 {
			continue
		}
		ng := weblayout.NavGroup{Label: g.label, Separator: g.key == GroupAdmin && mainVisible}
		for _, item := range g.items {
			ng.Items = append(ng.Items, weblayout.NavItem{
				Label: item.Label, Href: item.Href, IconPath: NavIcon(item.Href),
			})
		}
		out = append(out, ng)
	}
	return out
}

// IsActive reports whether current matches href by whole path segment.
func IsActive(current, href string) bool {
	return weblayout.NavActive(current, href)
}

// NavIcon returns an 18px line icon path; unknown modules get a neutral dot.
func NavIcon(href string) string {
	switch href {
	case "/admin/users":
		return "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M9 7a4 4 0 1 0 8 0a4 4 0 1 0-8 0"
	case "/admin/roles":
		return "M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"
	case "/admin/audit":
		return "M8 6h13 M8 12h13 M8 18h13 M3 6h.01 M3 12h.01 M3 18h.01"
	case "/admin/settings":
		return "M4 21v-7 M4 10V3 M12 21v-9 M12 8V3 M20 21v-5 M20 12V3 M1 14h6 M9 8h6 M17 16h6"
	case "/admin/backups":
		return "M21 8v13H3V8 M1 3h22v5H1z M10 12h4"
	case "/admin/tasks":
		return "M12 22a10 10 0 1 0 0-20a10 10 0 0 0 0 20z M12 6v6l4 2"
	default:
		return "M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18z"
	}
}
