// Package auditview renders the read-only audit log page.
package auditview

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"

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
	mux.HandleFunc("GET /admin/audit", h.list)
	return mux
}

// resolveTargets 把 target_id 翻成可读名称，避免页面只显示「用户 #1」。
// 同一页里同一个目标只查一次；查不到（已删除）就保持空，退回显示 ID。
func (h *Handler) resolveTargets(ctx context.Context, rows []store.AuditLog) map[string]string {
	out := make(map[string]string, len(rows))
	for _, row := range rows {
		if row.TargetType == "" || row.TargetID == "" {
			continue
		}
		key := row.TargetType + ":" + row.TargetID
		if _, ok := out[key]; ok {
			continue
		}
		id, err := strconv.ParseInt(row.TargetID, 10, 64)
		if err != nil {
			// 登录失败等事件直接把用户名写在 target_id 里，本身就可读。
			out[key] = row.TargetID
			continue
		}
		switch row.TargetType {
		case "user":
			if u, err := h.q.GetUserByID(ctx, id); err == nil {
				out[key] = u.Username
			}
		case "role":
			if rl, err := h.q.GetRoleByID(ctx, id); err == nil {
				out[key] = rl.Name
			}
		}
	}
	return out
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	q, eventType, outcome := values.Get("q"), values.Get("event_type"), values.Get("outcome")
	params := store.CountAuditLogsFilteredParams{Q: q, EventType: eventType, Outcome: outcome}
	count, err := h.q.CountAuditLogsFiltered(r.Context(), params)
	if err != nil {
		h.log.Error("audit count", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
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
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	s := ctxutil.Session(r.Context())
	names := h.resolveTargets(r.Context(), rows)
	view := List(rows, names, q, eventType, outcome, page, totalPages, count)
	if err := httpx.RenderOr500(w, r, http.StatusOK, layouts.Layout("审计日志", r.URL.Path, s, view)); err != nil {
		h.log.Error("render audit", "error", err)
	}
}
