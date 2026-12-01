// Package httpx provides buffered templ rendering and small HTTP helpers.
package httpx

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/a-h/templ"
)

// Render renders into a bytes.Buffer first. No header, Content-Type or status
// is written unless rendering succeeded, so a template failure can still be
// converted into a clean 500 by the recovery middleware.
func Render(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		return fmt.Errorf("render template: %w", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// RenderOr500 renders c and writes a clean 500 only when the template fails
// to render. A write failure happens after WriteHeader has committed the
// response (typically a client disconnect); in that case we just return the
// error and never try to append a second response.
func RenderOr500(w http.ResponseWriter, r *http.Request, status int, c templ.Component) error {
	var buf bytes.Buffer
	if err := c.Render(r.Context(), &buf); err != nil {
		Error(w, r, http.StatusInternalServerError, "internal server error")
		return fmt.Errorf("render template: %w", err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(buf.Bytes())
	return err
}

// ParseForm parses the request form and reports whether the caller may
// continue. MaxBytesReader errors become 413, all other errors 400. Returns
// false after writing the error response, so callers can simply `return`.
func ParseForm(w http.ResponseWriter, r *http.Request) bool {
	if err := r.ParseForm(); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "request entity too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "bad request", http.StatusBadRequest)
		}
		return false
	}
	return true
}

// Error writes a minimal, information-free error page.
func Error(w http.ResponseWriter, r *http.Request, status int, message string) {
	if IsHTMX(r) {
		w.Header().Set("HX-Retarget", "#form-errors")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><title>%d</title></head><body><main><h1>%d</h1><p>%s</p><a href="/">Home</a></main></body></html>`,
		status, status, htmlEscape(message))
}

// IsHTMX reports whether the request was issued by htmx.
func IsHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&#34;")
	s = strings.ReplaceAll(s, "'", "&#39;")
	return s
}
