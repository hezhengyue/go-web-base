// Package dashboard 渲染登录后的工作台首页。
//
// 首页刻意不展示内部权限码：它对终端用户没有业务价值，也不该成为信息泄露面。
// 权限相关的自检信息只在个人中心（/account）里按环境折叠展示。
package dashboard

import (
	"database/sql"
	"log/slog"
	"net/http"
	"time"

	"goweb/internal/config"
	"goweb/internal/platform/ctxutil"
	"goweb/internal/store"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
)

// recentEventLimit 是首页"最近动态"的条数。
const recentEventLimit = 5

// View 是工作台的渲染数据。计数字段用指针表达"无权限，不展示"，
// 避免用 0 冒充真实统计值。
type View struct {
	DisplayName string
	Roles       []string

	UserCount  *int64
	AuditCount *int64 // 近 24 小时
	Recent     []store.AuditLog
	ShowAudit  bool
}

// Handler 服务工作台首页。
type Handler struct {
	db  *sql.DB
	q   *store.Queries
	cfg config.Config
	log *slog.Logger
}

// New 构建工作台 handler。
func New(db *sql.DB, q *store.Queries, cfg config.Config, log *slog.Logger) *Handler {
	return &Handler{db: db, q: q, cfg: cfg, log: log}
}

// Routes 返回工作台子路由。
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dashboard", h.index)
	return mux
}

func (h *Handler) index(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	view := View{DisplayName: s.DisplayName, Roles: s.Roles}

	// 指标按权限分别取数：没有 users:read 就不去查用户总数，
	// 既省一次查询，也保证页面不泄露看不到的数据。
	if s.HasPermission("users:read") {
		if n, err := h.q.CountUsers(r.Context()); err == nil {
			view.UserCount = &n
		} else {
			h.log.Error("count users for dashboard", "error", err)
		}
	}
	if s.HasPermission("audit:read") {
		view.ShowAudit = true
		since := time.Now().Add(-24 * time.Hour).Unix()
		var n int64
		// store 里没有带时间窗的计数函数，这一条聚合查询就地执行。
		if err := h.db.QueryRowContext(r.Context(),
			`SELECT COUNT(*) FROM audit_logs WHERE created_at >= ?`, since).Scan(&n); err == nil {
			view.AuditCount = &n
		} else {
			h.log.Error("count recent audit events", "error", err)
		}
		if rows, err := h.q.ListAuditLogsFiltered(r.Context(),
			store.ListAuditLogsFilteredParams{Limit: recentEventLimit}); err == nil {
			view.Recent = rows
		} else {
			h.log.Error("list recent audit events", "error", err)
		}
	}

	if err := httpx.RenderOr500(w, r, http.StatusOK,
		layouts.Layout("工作台", r.URL.Path, s, Index(view))); err != nil {
		h.log.Error("render dashboard", "error", err)
	}
}
