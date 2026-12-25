package layouts

import (
	"context"
	"io"
	"strings"
	"testing"

	templpkg "github.com/a-h/templ"
	"github.com/hezhengyue/go-web-base/webui/assets"
	"github.com/hezhengyue/go-web-base/webui/static"
)

func renderShell(t *testing.T, props ShellProps) string {
	t.Helper()
	props.Body = templpkg.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, `<div id="shell-probe">body</div>`)
		return err
	})
	var b strings.Builder
	if err := Shell(props).Render(context.Background(), &b); err != nil {
		t.Fatalf("render shell: %v", err)
	}
	return b.String()
}

func TestShellLoadsPublicAssetsOnceAndExtrasSeparately(t *testing.T) {
	html := renderShell(t, ShellProps{
		Title: "页面标题",
		Site:  Site{Name: "测试站点", HomeURL: "/"},
		User:  &User{DisplayName: "张三", LogoutHref: "/logout"},
		Nav:   []NavGroup{{Items: []NavItem{{Label: "首页", Href: "/"}}}},
		ExtraStyles: []assets.Style{
			{Href: "/app-static/settings.css"},
		},
		ExtraScripts: []assets.Script{
			{Src: "/app-static/settings.js"},
		},
	})

	for _, style := range static.Styles() {
		if n := strings.Count(html, style.Href); n != 1 {
			t.Errorf("public style %s loaded %d times, want 1", style.Href, n)
		}
	}
	for _, script := range static.Scripts() {
		if n := strings.Count(html, script.Src); n != 1 {
			t.Errorf("public script %s loaded %d times, want 1", script.Src, n)
		}
	}
	if n := strings.Count(html, "/app-static/settings.css"); n != 1 {
		t.Errorf("extra style loaded %d times, want 1", n)
	}
	if n := strings.Count(html, "/app-static/settings.js"); n != 1 {
		t.Errorf("extra script loaded %d times, want 1", n)
	}
	htmx := static.Asset("vendor/htmx.min.js")
	if n := strings.Count(html, htmx); n != 1 {
		t.Errorf("htmx loaded %d times, want 1", n)
	}
	if !strings.Contains(html, `integrity="`+static.HTMXSRI+`"`) {
		t.Errorf("htmx script missing SRI integrity")
	}
	if strings.Contains(html, `href="/static/`) || strings.Contains(html, `src="/static/`) {
		t.Errorf("shell still references legacy /static/ path")
	}
	if !strings.Contains(html, `<div id="shell-probe">body</div>`) {
		t.Errorf("shell body not rendered")
	}
	if !strings.Contains(html, "页面标题") || !strings.Contains(html, "测试站点") {
		t.Errorf("shell title/site missing")
	}
}

func TestShellWithoutExtrasDoesNotDuplicate(t *testing.T) {
	html := renderShell(t, ShellProps{Title: "无扩展"})
	totalStyles := 0
	for _, style := range static.Styles() {
		n := strings.Count(html, style.Href)
		if n != 1 {
			t.Errorf("public style %s loaded %d times, want 1", style.Href, n)
		}
		totalStyles += n
	}
	if totalStyles != len(static.Styles()) {
		t.Errorf("unexpected style count %d", totalStyles)
	}
	if strings.Contains(html, "/app-static/") {
		t.Errorf("shell without extras should not reference /app-static/")
	}
}

func TestShellUnauthenticatedShowsBrandLogo(t *testing.T) {
	html := renderShell(t, ShellProps{
		Title: "登录",
		Site:  Site{Name: "测试站点", LogoURL: "/app-static/logo.png", HomeURL: "/"},
	})
	if !strings.Contains(html, `class="auth-brand"`) || !strings.Contains(html, "/app-static/logo.png") {
		t.Errorf("unauthenticated shell with logo should render auth-brand logo")
	}
}

func TestNavActiveRootPathIsExact(t *testing.T) {
	if !NavActive("/", "/") {
		t.Errorf("root path should be active at /")
	}
	for _, path := range []string{"/users", "/admin/users", "/admin/users/3", "/login"} {
		if NavActive(path, "/") {
			t.Errorf("root href should not be active at %q", path)
		}
	}
}

func TestNavActiveMatchesWholePathSegments(t *testing.T) {
	cases := []struct {
		current, href string
		want          bool
	}{
		{"/admin/users", "/admin/users", true},
		{"/admin/users/3/roles", "/admin/users", true},
		{"/admin/users/3", "/admin/users/", true},
		{"/admin/users", "/admin/users/", true},
		{"/admin/users/", "/admin/users", true},
		{"/admin/users2", "/admin/users", false},
		{"/admin", "/admin/users", false},
		{"", "/admin/users", false},
		{"/admin/users", "", false},
	}
	for _, c := range cases {
		if got := NavActive(c.current, c.href); got != c.want {
			t.Errorf("NavActive(%q, %q) = %v, want %v", c.current, c.href, got, c.want)
		}
	}
}

func TestAuthBodyClass(t *testing.T) {
	if got := authBodyClass(ShellProps{User: &User{DisplayName: "张三"}}); got != "authed" {
		t.Errorf("authed user body class = %q, want authed", got)
	}
	if got := authBodyClass(ShellProps{}); got != "" {
		t.Errorf("unauthenticated body class = %q, want empty", got)
	}
}

func TestShellAuthedWithoutNavReservesAppbarAndHidesToggle(t *testing.T) {
	html := renderShell(t, ShellProps{
		Title: "个人中心",
		Site:  Site{Name: "测试站点", HomeURL: "/"},
		User:  &User{DisplayName: "张三", LogoutHref: "/logout"},
	})
	if !strings.Contains(html, `class="authed"`) && !strings.Contains(html, `class="authed `) && !strings.Contains(html, ` class="authed"`) {
		t.Errorf("authed shell body should carry authed class")
	}
	if strings.Contains(html, "appbar-toggle") {
		t.Errorf("shell without nav should not render the collapse toggle")
	}
}

func TestShellTitleUsesSemanticH1(t *testing.T) {
	html := renderShell(t, ShellProps{
		Title: "系统设置",
		Site:  Site{Name: "测试站点", HomeURL: "/"},
		User:  &User{DisplayName: "张三", LogoutHref: "/logout"},
		Nav:   []NavGroup{{Items: []NavItem{{Label: "首页", Href: "/"}}}},
	})
	if !strings.Contains(html, `<h1 class="appbar-title"`) {
		t.Errorf("page title should render as semantic <h1 class=\"appbar-title\">, got: %s", html)
	}
	if strings.Contains(html, `<span class="appbar-title"`) {
		t.Errorf("page title should not render as a span")
	}
}
