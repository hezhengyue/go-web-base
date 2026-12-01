// Package auditview renders the read-only audit log page.
package auditview

import (
	"log/slog"
	"net/http"

	"goweb/internal/platform/ctxutil"
	"goweb/internal/store"
	"goweb/internal/web/components"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
)

const pageSize = 20

// Handler serves the audit log.
type Handler struct {
	q   store.Querier
	log *slog.Logger
}

// New builds the audit view handler.
func New(q store.Querier, log *slog.Logger) *Handler { return &Handler{q: q, log: log} }

// Routes returns the audit sub-router.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /audit", h.list)
	return mux
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	q, eventType, outcome := values.Get("q"), values.Get("event_type"), values.Get("outcome")
	params := store.CountAuditLogsFilteredParams{Q: q, EventType: eventType, Outcome: outcome}
	count, err := h.q.CountAuditLogsFiltered(r.Context(), params)
	if err != nil {
		h.log.Error("audit count", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "service temporarily unavailable")
		return
	}
	totalPages := int((count + pageSize - 1) / pageSize)
	if totalPages < 1 {
		totalPages = 1
	}
	page := components.ParsePage(values.Get("page"), totalPages)
	rows, err := h.q.ListAuditLogsFiltered(r.Context(), store.ListAuditLogsFilteredParams{
		Q: q, EventType: eventType, Outcome: outcome,
		Limit: pageSize, Offset: int64((page - 1) * pageSize),
	})
	if err != nil {
		h.log.Error("audit list", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "service temporarily unavailable")
		return
	}
	s := ctxutil.Session(r.Context())
	view := List(rows, q, eventType, outcome, page, totalPages, count)
	if err := httpx.RenderOr500(w, r, http.StatusOK, layouts.Layout("Audit log", s, view)); err != nil {
		h.log.Error("render audit", "error", err)
	}
}
