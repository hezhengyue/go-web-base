package users

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/your-org/go-web-base/internal/platform/audit"
	"github.com/your-org/go-web-base/internal/platform/csvx"
	"github.com/your-org/go-web-base/internal/store"
	"github.com/your-org/go-web-base/internal/web/httpx"
)

// usersExportMaxRows 与审计导出对齐：给筛选条件留出收窄空间，避免把全量用户
// 一次性塞进内存或生成一个过大的 CSV。
const usersExportMaxRows = 20000

// userExportValues 把一行用户数据摊成 schema 需要的原始值（未套 Format）。
// 放在业务层，是因为"哪个数据库字段对应哪个 Key"只有业务知道。
func userExportValues(row store.ListUsersFilteredAllRow) map[string]string {
	return map[string]string{
		"id":           strconv.FormatInt(row.ID, 10),
		"username":     row.Username,
		"display_name": row.DisplayName,
		"email":        row.Email,
		"role":         row.RoleNames,
		"status":       row.Status,
		"created_at":   strconv.FormatInt(row.CreatedAt, 10),
	}
}

// exportUsers 按用户列表页当前的筛选条件导出 CSV。只读操作，权限与列表页一致
// （users:read），列由 userSchema 决定：只导出业务字段，绝不带密码哈希、会话。
//
// 表头与导入共用同一份字段定义（docs/csv-schema.md）：导出给全量列，导入只认
// 其中四列，ID、状态、创建时间在导入时被忽略。这样"导出 → 删掉已有行 → 补新行
// → 上传"能直接走通，同时 CSV 永远不会成为改状态或改密码的通道。
func (h *Handler) exportUsers(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	keyword, status := values.Get("q"), values.Get("status")

	// 只查一次：用"上限+1"探测真实条数。先 COUNT 再列表会留一个并发窗口——
	// 两次查询之间新增或删除用户，会让审计数量与实际导出行数不一致，也可能
	// 第一次没超限、第二次被 SQL 的 LIMIT 静默截断。
	rows, err := h.q.ListUsersFilteredAll(r.Context(), store.ListUsersFilteredAllParams{
		Q: keyword, Status: status, Limit: usersExportMaxRows + 1,
	})
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	if len(rows) > usersExportMaxRows {
		httpx.Error(w, r, http.StatusBadRequest,
			fmt.Sprintf("当前筛选结果超过单次导出上限 %d 条，请缩小范围后重试", usersExportMaxRows))
		return
	}

	// 先把整张表排好再写响应：中途发现缺字段时还能返回 500，而不是留下一个
	// 只有一半记录的 CSV。
	records := make([][]string, 0, len(rows))
	for _, row := range rows {
		rec, err := userSchema.ExportRow(userExportValues(row))
		if err != nil {
			h.log.Error("format users export row", "user_id", row.ID, "error", err)
			h.backendError(w, r, err)
			return
		}
		records = append(records, rec)
	}

	// 导出分两段记审计：查询和字段格式化都完成后、写响应头之前先记“发起”，
	// 审计失败就拒绝本次导出；响应写完后单独记“服务端写出结果”，不再把
	// “已经开始写响应”误标成客户端已成功保存文件。
	a := h.actor(r)
	if err := h.rec.Record(r.Context(), audit.Event{
		EventType:  audit.EventAuthorization,
		Module:     "users",
		Action:     audit.ActionExport,
		Outcome:    audit.OutcomeSuccess,
		ActorID:    a.ID,
		ActorName:  a.Name,
		IP:         a.IP,
		UserAgent:  a.UserAgent,
		RequestID:  a.RequestID,
		TargetType: "users",
		Detail: map[string]any{
			"q":      keyword,
			"status": status,
			"count":  len(rows),
			"phase":  audit.ExportPhaseStarted,
		},
	}); err != nil {
		h.backendError(w, r, fmt.Errorf("write users export audit: %w", err))
		return
	}
	recordResult := func(outcome, phase string, writeErr error) {
		detail := map[string]any{
			"q":      keyword,
			"status": status,
			"count":  len(rows),
			"phase":  phase,
		}
		if writeErr != nil {
			detail["error"] = writeErr.Error()
		}
		if err := h.rec.Record(r.Context(), audit.Event{
			EventType:  audit.EventAuthorization,
			Module:     "users",
			Action:     audit.ActionExportResult,
			Outcome:    outcome,
			ActorID:    a.ID,
			ActorName:  a.Name,
			IP:         a.IP,
			UserAgent:  a.UserAgent,
			RequestID:  a.RequestID,
			TargetType: "users",
			Detail:     detail,
		}); err != nil {
			h.log.Error("audit users export result", "error", err)
		}
	}

	filename := csvx.SanitiseFilename("users-"+time.Now().Format("20060102-150405"), "csv")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	cw, err := csvx.NewWriter(w, csvx.WriterOptions{})
	if err != nil {
		h.log.Error("users export writer", "error", err)
		recordResult(audit.OutcomeFailure, audit.ExportPhaseFailed, err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	var writeErr error
	if err := cw.Write(userSchema.ExportHeaders()); err != nil {
		writeErr = err
	}
	for _, rec := range records {
		if err := cw.Write(rec); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	if err := cw.Flush(); err != nil && writeErr == nil {
		writeErr = err
	}
	if writeErr != nil {
		h.log.Error("users export write", "error", writeErr)
		recordResult(audit.OutcomeFailure, audit.ExportPhaseFailed, writeErr)
		return
	}
	recordResult(audit.OutcomeSuccess, audit.ExportPhaseWritten, nil)
}
