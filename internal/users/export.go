package users

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"goweb/internal/platform/audit"
	"goweb/internal/platform/csvx"
	"goweb/internal/store"
	"goweb/internal/web/httpx"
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

	// 先写审计再发数据：审计失败时直接拒绝本次导出，避免"用户数据已经
	// 下载、审计表里却没有记录"。查询已经完成，条数在写响应头之前就确定。
	a := h.actor(r)
	if err := h.rec.Record(r.Context(), audit.Event{
		EventType:  "authorization",
		Module:     "users",
		Action:     "export",
		Outcome:    "success",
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
		},
	}); err != nil {
		h.backendError(w, r, fmt.Errorf("write users export audit: %w", err))
		return
	}

	filename := csvx.SanitiseFilename("users-"+time.Now().Format("20060102-150405"), "csv")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	cw, err := csvx.NewWriter(w, csvx.WriterOptions{})
	if err != nil {
		h.log.Error("users export writer", "error", err)
		httpx.Error(w, r, http.StatusInternalServerError, "服务器内部错误，请稍后重试")
		return
	}
	_ = cw.Write(userSchema.ExportHeaders())
	for _, rec := range records {
		_ = cw.Write(rec)
	}
	if err := cw.Flush(); err != nil {
		h.log.Error("users export write", "error", err)
	}
}
