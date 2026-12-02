// Package auditview renders the read-only audit log page.
package auditview

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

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

// resolveTargets 把 target_id 翻成可读名称，避免页面只显示一个裸 ID。
// 优先级：审计行里存的目标名（账号删了也还在）→ 当前库里的用户名/角色名
// → target_id 本身（登录失败这类记录存的就是用户名）。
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
		if name := detailTargetName(row.Detail); name != "" {
			out[key] = name
			continue
		}
		id, err := strconv.ParseInt(row.TargetID, 10, 64)
		if err != nil {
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

// detailTargetName 从审计明细里取写入时保存的目标名。
// 新记录带 target_name，早期记录用 username / role_name 兜底。
func detailTargetName(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return ""
	}
	for _, key := range []string{"target_name", "username", "role_name"} {
		if v, ok := fields[key].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// dayRange 把两个 YYYY-MM-DD 日期转成 [起, 止) 的 Unix 秒区间，按服务器
// 本地时区解释；解析失败或为空都返回 0（表示该侧不限制）。
func dayRange(from, to string) (int64, int64) {
	var start, end int64
	if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(from), time.Local); err == nil {
		start = t.Unix()
	}
	if t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(to), time.Local); err == nil {
		end = t.AddDate(0, 0, 1).Unix()
	}
	return start, end
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	q, eventType, outcome := values.Get("q"), values.Get("event_type"), values.Get("outcome")
	from, to := values.Get("from"), values.Get("to")
	createdFrom, createdTo := dayRange(from, to)
	params := store.CountAuditLogsFilteredParams{
		Q: q, EventType: eventType, Outcome: outcome,
		CreatedFrom: createdFrom, CreatedTo: createdTo,
	}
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
		CreatedFrom: createdFrom, CreatedTo: createdTo,
		Limit: pageSize, Offset: int64((page - 1) * pageSize),
	})
	if err != nil {
		h.log.Error("audit list", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	s := ctxutil.Session(r.Context())
	names := h.resolveTargets(r.Context(), rows)
	view := List(rows, names, q, eventType, outcome, from, to, page, totalPages, count)
	if err := httpx.RenderOr500(w, r, http.StatusOK, layouts.Layout("审计日志", r.URL.Path, s, view)); err != nil {
		h.log.Error("render audit", "error", err)
	}
}
