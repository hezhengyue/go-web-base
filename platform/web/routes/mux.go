// Package routes provides a ServeMux that also records the patterns it owns.
//
// The application keeps one authoritative "pattern + permission" table. A
// plain http.ServeMux cannot be enumerated, so a route added inside a module
// but forgotten in that table used to be invisible to structural checks (a
// fail-open permission gap). Recording patterns at registration time lets the
// assembler reject any mismatch at startup.
package routes

import "net/http"

// Mux is a http.Handler backed by http.ServeMux with an auditable pattern list.
type Mux struct {
	mux      *http.ServeMux
	Patterns []string
}

// New returns an empty mux.
func New() *Mux { return &Mux{mux: http.NewServeMux()} }

// Handle registers a handler and records its pattern.
func (m *Mux) Handle(pattern string, handler http.Handler) {
	m.Patterns = append(m.Patterns, pattern)
	m.mux.Handle(pattern, handler)
}

// HandleFunc registers a handler function and records its pattern.
func (m *Mux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.Patterns = append(m.Patterns, pattern)
	m.mux.HandleFunc(pattern, handler)
}

// ServeHTTP implements http.Handler.
func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) { m.mux.ServeHTTP(w, r) }

// Has reports whether the pattern was registered on this mux.
func (m *Mux) Has(pattern string) bool {
	for _, p := range m.Patterns {
		if p == pattern {
			return true
		}
	}
	return false
}
