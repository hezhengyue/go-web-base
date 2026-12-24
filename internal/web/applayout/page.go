package applayout

import (
	templpkg "github.com/a-h/templ"
	"github.com/your-org/go-web-base/internal/platform/session"
	"github.com/your-org/go-web-base/internal/web/appnav"
	"github.com/your-org/go-web-base/internal/web/appstatic"
	"github.com/your-org/go-web-base/internal/web/flash"
	"github.com/your-org/go-web-base/webui/components"
	weblayout "github.com/your-org/go-web-base/webui/layouts"
)

// Page is the single page adapter for go-web-base. All project-specific data
// is mapped here; public CSS/JS are loaded by Shell itself, while ExtraStyles
// and ExtraScripts only add Base-owned /app-static/ resources.
func Page(title, currentPath string, s session.SessionInfo, body templpkg.Component) templpkg.Component {
	props := weblayout.ShellProps{
		Title:       title,
		CurrentPath: currentPath,
		Site: weblayout.Site{
			Name:       SiteName(),
			LogoURL:    LogoURL(),
			FaviconURL: FaviconURL(),
			HomeURL:    "/",
		},
		Nav:          appnav.Groups(s),
		CSRFName:     "_csrf",
		CSRFValue:    s.CSRF,
		ExtraStyles:  appstatic.Styles(),
		ExtraScripts: appstatic.Scripts(),
		Body:         body,
	}
	if s.Authenticated() {
		props.User = &weblayout.User{
			DisplayName: s.DisplayName,
			AccountHref: "/account",
			LogoutHref:  "/logout",
		}
	}
	if n := flash.Lookup(s.Flash); n.Text != "" {
		props.Flash = &components.ToastProps{Tone: n.Tone, Message: n.Text, Duration: n.Duration}
	}
	return weblayout.Shell(props)
}
