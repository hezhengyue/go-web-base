// Package settingsview 渲染系统设置页：站点名称、登录页公告等文案类配置。
package settingsview

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"

	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/settings"
	"goweb/internal/store"
	"goweb/internal/web/components"
	"goweb/internal/web/flash"
	"goweb/internal/web/httpx"
	"goweb/internal/web/layouts"
)

// Handler 提供系统设置的读取与保存。
type Handler struct {
	db  *sql.DB
	q   *store.Queries
	st  *settings.Store
	log *slog.Logger
}

// New 构建设置页处理器。
func New(db *sql.DB, q *store.Queries, st *settings.Store, log *slog.Logger) *Handler {
	return &Handler{db: db, q: q, st: st, log: log}
}

// Routes 返回设置子路由。
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/settings", h.form)
	mux.HandleFunc("GET /admin/settings/dialog", h.dialog)
	mux.HandleFunc("POST /admin/settings", h.save)
	return mux
}

func (h *Handler) form(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	view := Form(s.CSRF, h.st.Items(), s.HasPermission("settings:write"), "")
	if err := httpx.RenderOr500(w, r, http.StatusOK, layouts.Layout("系统设置", r.URL.Path, s, view)); err != nil {
		h.log.Error("render settings", "error", err)
	}
}

// dialog 只渲染修改配置弹框，由设置页 hx-get 到 #dialog-slot。
func (h *Handler) dialog(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	if err := httpx.RenderOr500(w, r, http.StatusOK, Dialog(s.CSRF, h.st.Items())); err != nil {
		h.log.Error("render settings dialog", "error", err)
	}
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	s := ctxutil.Session(r.Context())
	values := make(map[string]string, len(settings.Definitions()))
	for _, d := range settings.Definitions() {
		// 只处理表单里真实提交的键：settings.Update 把“留空”解释为恢复默认值，
		// 如果把未提交项按空串塞进去，将来分页面保存时会误清其他页的配置。
		if r.PostForm.Has(d.Key) {
			values[d.Key] = r.PostFormValue(d.Key)
		}
	}
	if _, err := settings.Update(r.Context(), h.db, h.q, h.log, values, settings.Actor{
		ID: s.UserID, Name: s.Username, IP: ctxutil.ClientIP(r.Context()),
		UserAgent: r.UserAgent(), RequestID: ctxutil.RequestID(r.Context()),
	}); err != nil {
		if errors.Is(err, settings.ErrInvalidSetting) {
			h.writeError(w, r, err.Error())
			return
		}
		h.log.Error("save settings", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	// 事务已提交，刷新缓存与站点名称，让新配置立即对下一次渲染生效。
	if err := h.st.Load(r.Context()); err != nil {
		h.log.Error("refresh settings cache", "error", err)
	}
	layouts.SetSiteName(h.st.Get("site_name"))
	flash.Set(w, "settings_saved", s.SecureCookie)
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/admin/settings")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, message string) {
	if httpx.IsHTMX(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = components.Errors(message).Render(r.Context(), w)
		return
	}
	httpx.Error(w, r, http.StatusBadRequest, message)
}
