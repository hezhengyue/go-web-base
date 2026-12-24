// Package applayout converts go-web-base's session, branding and flash data
// into the generic shell props required by webui/layouts. It contains no
// second markup, CSS or JavaScript implementation.
package applayout

import "github.com/your-org/go-web-base/internal/platform/appstate"

// SetBranding updates the site logo and favicon file names. The value lives in
// the shared appstate snapshot; there is no per-package mutable global left.
func SetBranding(logo, favicon string) {
	appstate.Update(func(s *appstate.Snapshot) {
		s.Logo = appstate.SafeBrandName(logo)
		s.Favicon = appstate.SafeBrandName(favicon)
	})
}

// LogoURL returns the nav logo URL, or an empty string when unset.
func LogoURL() string {
	if b := appstate.Current(); b.Logo != "" {
		return "/branding/" + b.Logo
	}
	return ""
}

// FaviconName returns the browser icon file name, or an empty string.
func FaviconName() string { return appstate.Current().Favicon }

// FaviconURL returns the favicon URL, or an empty string when unset.
func FaviconURL() string {
	if name := FaviconName(); name != "" {
		return "/branding/" + name
	}
	return ""
}

// SiteName returns the current site name.
func SiteName() string { return appstate.Current().SiteName }

// SetSiteName updates the site name; empty values fall back to GoWeb.
func SetSiteName(name string) {
	appstate.Update(func(s *appstate.Snapshot) {
		s.SiteName = name
	})
}
