// Package settingsview 渲染系统设置页：所有配置在一张表单里直接修改、保存。
package settingsview

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"net/url"

	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/settings"
	"goweb/internal/store"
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
	mux.HandleFunc("POST /admin/settings", h.save)
	mux.HandleFunc("POST /admin/settings/reset", h.reset)
	return mux
}

func (h *Handler) form(w http.ResponseWriter, r *http.Request) {
	h.renderForm(w, r, http.StatusOK, h.st.Items(), "")
}

// renderForm 统一渲染整页表单。校验失败时把用户刚提交的值带回输入框，
// 避免改了一大段后因为一个小错误被清空。
func (h *Handler) renderForm(w http.ResponseWriter, r *http.Request, status int, items []settings.Item, message string) {
	s := ctxutil.Session(r.Context())
	view := Form(s.CSRF, items, s.HasPermission("settings:write"), message)
	if err := httpx.RenderOr500(w, r, status, layouts.Layout("系统设置", r.URL.Path, s, view)); err != nil {
		h.log.Error("render settings", "error", err)
	}
}

// submittedItems 覆盖表单里真实提交的值，未提交项保持当前值。
func submittedItems(items []settings.Item, form url.Values) []settings.Item {
	for i := range items {
		if form.Has(items[i].Key) {
			items[i].Value = form.Get(items[i].Key)
		}
	}
	return items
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
	if _, err := settings.Update(r.Context(), h.db, h.q, h.log, values, h.actor(r)); err != nil {
		if errors.Is(err, settings.ErrInvalidSetting) {
			h.renderForm(w, r, http.StatusBadRequest, submittedItems(h.st.Items(), r.PostForm), err.Error())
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

// reset 删除已登记的配置项，让所有设置回到代码默认值。
func (h *Handler) reset(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	s := ctxutil.Session(r.Context())
	if _, err := settings.ResetDefaults(r.Context(), h.db, h.q, h.log, h.actor(r)); err != nil {
		h.log.Error("reset settings", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	if err := h.st.Load(r.Context()); err != nil {
		h.log.Error("refresh settings cache", "error", err)
	}
	layouts.SetSiteName(h.st.Get("site_name"))
	flash.Set(w, "settings_reset", s.SecureCookie)
	http.Redirect(w, r, "/admin/settings", http.StatusSeeOther)
}

func (h *Handler) actor(r *http.Request) settings.Actor {
	s := ctxutil.Session(r.Context())
	return settings.Actor{
		ID: s.UserID, Name: s.Username, IP: ctxutil.ClientIP(r.Context()),
		UserAgent: r.UserAgent(), RequestID: ctxutil.RequestID(r.Context()),
	}
}
