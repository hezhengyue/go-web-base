// Package dashboard renders the post-login landing page.
package dashboard

import (
	"log/slog"
	"net/http"

	"goweb/internal/platform/ctxutil"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
)

// Handler serves the dashboard.
type Handler struct{ log *slog.Logger }

// New builds the dashboard handler.
func New(log *slog.Logger) *Handler { return &Handler{log: log} }

// Routes returns the dashboard sub-router.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dashboard", h.index)
	return mux
}

func (h *Handler) index(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	view := Index(s.DisplayName, s.Roles, s.Permissions)
	if err := httpx.RenderOr500(w, r, http.StatusOK, layouts.Layout("Dashboard", s, view)); err != nil {
		h.log.Error("render dashboard", "error", err)
	}
}
