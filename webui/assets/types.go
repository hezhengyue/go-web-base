// Package assets contains generic front-end resource types shared by the
// public layout and the embedded asset package. It intentionally depends only
// on the standard library so webui/layouts and webui/static never import each
// other.
package assets

// Style is a stylesheet reference. Href may be a local public asset URL
// returned by static.Asset or a project-owned /app-static/ URL.
type Style struct {
	Href string
}

// Script is a script reference. Module adds type="module"; scripts are loaded
// with defer otherwise.
type Script struct {
	Src    string
	Module bool
}
