// Package auditview renders the read-only audit log page.
package auditview

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/your-org/go-web-base/internal/platform/audit"
	"github.com/your-org/go-web-base/internal/platform/csvx"
	"github.com/your-org/go-web-base/internal/platform/ctxutil"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/web/applayout"
	"github.com/your-org/go-web-base/internal/web/httpx"
	"github.com/your-org/go-web-base/internal/web/labels"
	"github.com/your-org/go-web-base/internal/web/routes"
	"github.com/your-org/go-web-base/webui/components"
)

const defaultPageSize = 20

func parsePageSize(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return defaultPageSize
	}
	switch n {
	case 10, 20, 50, 100:
		return n
	default:
		return defaultPageSize
	}
}

// exportLimit 是单次导出的行数上限：给筛选条件留出收窄空间，也避免把
// 一次请求的全部结果都堆进内存。超出时请用日期或关键词缩小范围。
const exportLimit = 20000

// Handler serves the audit log.
type Handler struct {
	q   store.Querier
	rec *audit.Recorder
	log *slog.Logger
}

// New builds the audit view handler.
func New(q store.Querier, rec *audit.Recorder, log *slog.Logger) *Handler {
	return &Handler{q: q, rec: rec, log: log}
}

// Routes returns the audit sub-router.
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /admin/audit", h.list)
	mux.HandleFunc("GET /admin/audit/export", h.export)
	return mux
}

// resolveTargets 把 target_id 翻成可读名称，避免页面只显示一个裸 ID。
// 优先级：审计行里存的目标名（账号删了也还在）→ 当前库里的用户名/角色名
// → target_id 本身（登录失败这类记录存的就是用户名）。
func (h *Handler) resolveTargets(ctx context.Context, rows []store.AuditLog) map[string]string {
	out := make(map[string]string, len(rows))
	// 目标名称改成每个请求最多两条整表查询后建映射，避免导出 2 万条时
	// 对每个不同 target_id 逐条查用户/角色（N+1）。
	var users, roles map[int64]string
	usersLoaded, rolesLoaded := false, false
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
			if !usersLoaded {
				usersLoaded = true
				users = make(map[int64]string)
				if list, err := h.q.ListUserNames(ctx); err == nil {
					for _, u := range list {
						users[u.ID] = u.Username
					}
				}
			}
			out[key] = users[id]
		case "role":
			if !rolesLoaded {
				rolesLoaded = true
				roles = make(map[int64]string)
				if list, err := h.q.ListRoleNames(ctx); err == nil {
					for _, rl := range list {
						roles[rl.ID] = rl.Name
					}
				}
			}
			out[key] = roles[id]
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
// 本地时区解释。空串表示该侧不限制；非空但格式错误时返回 error，不能当成
// "不过滤"静默放过——那会让用户以为按日期查了，实际拿到了全量数据。
// from 晚于 to 也直接拒绝。
func dayRange(from, to string) (int64, int64, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	var start, end int64
	if from != "" {
		t, err := time.ParseInLocation("2006-01-02", from, time.Local)
		if err != nil {
			return 0, 0, fmt.Errorf("开始日期格式不正确，应为 YYYY-MM-DD")
		}
		start = t.Unix()
	}
	if to != "" {
		t, err := time.ParseInLocation("2006-01-02", to, time.Local)
		if err != nil {
			return 0, 0, fmt.Errorf("结束日期格式不正确，应为 YYYY-MM-DD")
		}
		end = t.AddDate(0, 0, 1).Unix()
	}
	if start > 0 && end > 0 && start >= end {
		return 0, 0, fmt.Errorf("开始日期不能晚于结束日期")
	}
	return start, end, nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	q, eventType, outcome := values.Get("q"), values.Get("event_type"), values.Get("outcome")
	from, to := values.Get("from"), values.Get("to")
	createdFrom, createdTo, rangeErr := dayRange(from, to)
	if rangeErr != nil {
		httpx.Error(w, r, http.StatusBadRequest, rangeErr.Error())
		return
	}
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
	pageSize := parsePageSize(values.Get("page_size"))
	totalPages := int((count + int64(pageSize) - 1) / int64(pageSize))
	if totalPages < 1 {
		totalPages = 1
	}
	page := components.ParsePage(values.Get("page"), totalPages)
	rows, err := h.q.ListAuditLogsFiltered(r.Context(), store.ListAuditLogsFilteredParams{
		Q: q, EventType: eventType, Outcome: outcome,
		CreatedFrom: createdFrom, CreatedTo: createdTo,
		Limit: int64(pageSize), Offset: int64((page - 1) * pageSize),
	})
	if err != nil {
		h.log.Error("audit list", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	s := ctxutil.Session(r.Context())
	names := h.resolveTargets(r.Context(), rows)
	view := List(rows, names, q, eventType, outcome, from, to, page, pageSize, totalPages, count)
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page("审计日志", r.URL.Path, s, view)); err != nil {
		h.log.Error("render audit", "error", err)
	}
}

// export 按页面当前的筛选条件导出 CSV，格式含 UTF-8 BOM，Excel 直接打开
// 不会乱码。权限与列表页一致，只读即可导出。CSV 的 BOM、转义与公式注入
// 防护统一由 csvx 负责，这里只关心列的含义。
func (h *Handler) export(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	q, eventType, outcome := values.Get("q"), values.Get("event_type"), values.Get("outcome")
	createdFrom, createdTo, rangeErr := dayRange(values.Get("from"), values.Get("to"))
	if rangeErr != nil {
		httpx.Error(w, r, http.StatusBadRequest, rangeErr.Error())
		return
	}
	rows, err := h.q.ListAuditLogsFiltered(r.Context(), store.ListAuditLogsFilteredParams{
		Q: q, EventType: eventType, Outcome: outcome,
		CreatedFrom: createdFrom, CreatedTo: createdTo,
		Limit: exportLimit, Offset: 0,
	})
	if err != nil {
		h.log.Error("audit export query", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	names := h.resolveTargets(r.Context(), rows)

	// 先把整张表格式化完，再写“发起”审计，最后才发响应。这样格式错误不会
	// 留下一条“已导出”的假记录，审计失败也能在响应开始前拒绝。
	records := make([][]string, 0, len(rows)+1)
	records = append(records, []string{"时间", "事件类型", "模块", "动作", "结果", "操作者", "来源IP", "目标类型", "目标", "明细"})
	for _, row := range rows {
		target := ""
		if row.TargetType != "" {
			target = labels.TargetType(row.TargetType)
			if name := names[row.TargetType+":"+row.TargetID]; name != "" {
				target += " " + name
			}
		}
		records = append(records, []string{
			time.Unix(row.CreatedAt, 0).Format("2006-01-02 15:04:05"),
			labels.EventType(row.EventType),
			labels.ModuleFor(row.EventType, row.Module),
			labels.Action(row.Action),
			labels.Outcome(row.Outcome),
			row.ActorName,
			row.Ip,
			labels.TargetType(row.TargetType),
			target,
			labels.Detail(row.Detail),
		})
	}

	s := ctxutil.Session(r.Context())
	outcomeFilter := outcome
	record := func(action, outcome, phase string, writeErr error) error {
		if h.rec == nil {
			return nil
		}
		detail := map[string]any{
			"q":          q,
			"event_type": eventType,
			"outcome":    outcomeFilter,
			"from":       values.Get("from"),
			"to":         values.Get("to"),
			"count":      len(rows),
			"phase":      phase,
		}
		if writeErr != nil {
			detail["error"] = writeErr.Error()
		}
		return h.rec.Record(r.Context(), audit.Event{
			EventType: audit.EventAuthorization,
			Module:    "audit",
			Action:    action,
			Outcome:   outcome,
			ActorID:   s.UserID,
			ActorName: s.Username,
			IP:        ctxutil.ClientIP(r.Context()),
			UserAgent: r.UserAgent(),
			RequestID: ctxutil.RequestID(r.Context()),
			Detail:    detail,
		})
	}
	if err := record(audit.ActionExport, audit.OutcomeSuccess, audit.ExportPhaseStarted, nil); err != nil {
		h.log.Error("audit audit export", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition",
		`attachment; filename="audit-`+time.Now().Format("20060102-150405")+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	cw, err := csvx.NewWriter(w, csvx.WriterOptions{})
	if err != nil {
		h.log.Error("audit export writer", "error", err)
		if err := record(audit.ActionExportResult, audit.OutcomeFailure, audit.ExportPhaseFailed, err); err != nil {
			h.log.Error("audit audit export result", "error", err)
		}
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	var writeErr error
	for _, rec := range records {
		if err := cw.Write(rec); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if err := cw.Flush(); err != nil && writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		h.log.Error("audit export write", "error", writeErr)
		if err := record(audit.ActionExportResult, audit.OutcomeFailure, audit.ExportPhaseFailed, writeErr); err != nil {
			h.log.Error("audit audit export result", "error", err)
		}
		return
	}
	if err := record(audit.ActionExportResult, audit.OutcomeSuccess, audit.ExportPhaseWritten, nil); err != nil {
		h.log.Error("audit audit export result", "error", err)
	}
}
