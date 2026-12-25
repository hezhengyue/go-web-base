package layouts

import (
	"strings"

	templpkg "github.com/a-h/templ"
	"github.com/hezhengyue/go-web-base/webui/assets"
	"github.com/hezhengyue/go-web-base/webui/components"
	"github.com/hezhengyue/go-web-base/webui/static"
)

type Site struct {
	Name       string
	LogoURL    string
	FaviconURL string
	HomeURL    string
}

type User struct {
	DisplayName string
	AccountHref string
	LogoutHref  string
}

type NavItem struct {
	Label    string
	Href     string
	IconPath string
}

type NavGroup struct {
	Label     string
	Items     []NavItem
	Separator bool
}

// ShellProps is the only input to the public HTML shell. Public CSS/JS are
// loaded automatically by Shell; ExtraStyles and ExtraScripts are strictly for
// project-owned /app-static/ resources.
type ShellProps struct {
	Title        string
	CurrentPath  string
	Lang         string
	Site         Site
	User         *User
	Nav          []NavGroup
	Flash        *components.ToastProps
	CSRFName     string
	CSRFValue    string
	ExtraStyles  []assets.Style
	ExtraScripts []assets.Script
	Body         templpkg.Component
}

// NavActive reports whether href matches the current path by whole path
// segment, so /admin/users stays active on /admin/users/3/roles. Trailing
// slashes are normalized on both sides, so /users and /users/ compare equal.
// A root href "/" is special-cased to exact match only, otherwise TrimSuffix
// makes the base empty and every path would match.
func NavActive(currentPath, href string) bool {
	currentPath = trimNavSlash(currentPath)
	href = trimNavSlash(href)
	if href == "" || currentPath == "" {
		return false
	}
	if href == "/" {
		return currentPath == "/"
	}
	if currentPath == href {
		return true
	}
	return strings.HasPrefix(currentPath, href+"/")
}

// trimNavSlash removes a trailing slash, keeping the root path "/" intact.
func trimNavSlash(p string) string {
	if p != "/" {
		return strings.TrimSuffix(p, "/")
	}
	return p
}

func navClass(currentPath, href string) string {
	if NavActive(currentPath, href) {
		return "active"
	}
	return ""
}

// authBodyClass marks the logged-in layout explicitly, so CSS can distinguish
// "authenticated" from "has a visible nav". A logged-in user with no nav items
// still needs the appbar reserved space, which :has(header.top nav) cannot tell.
func authBodyClass(p ShellProps) string {
	if p.User != nil {
		return "authed"
	}
	return ""
}

func shellStyles(p ShellProps) []assets.Style {
	out := append([]assets.Style{}, static.Styles()...)
	out = append(out, p.ExtraStyles...)
	return out
}

func shellScripts(p ShellProps) []assets.Script {
	out := append([]assets.Script{}, static.Scripts()...)
	out = append(out, p.ExtraScripts...)
	return out
}

func siteName(p ShellProps) string {
	if strings.TrimSpace(p.Site.Name) != "" {
		return p.Site.Name
	}
	return "GoWeb"
}

func siteHome(p ShellProps) string {
	if p.Site.HomeURL != "" {
		return p.Site.HomeURL
	}
	return "/"
}

func shellLang(p ShellProps) string {
	if p.Lang != "" {
		return p.Lang
	}
	return "zh-CN"
}

func pageTitle(p ShellProps) string {
	if strings.TrimSpace(p.Title) == "" {
		return siteName(p)
	}
	return p.Title + " · " + siteName(p)
}
