// Package tasksview serves the task center history list, detail, events and
// cancel/delete actions for the signed-in user's own tasks. It never bypasses
// taskcenter ownership checks.
package tasksview

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/applayout"
	"github.com/hezhengyue/go-web-base/platform/web/flash"
	"github.com/hezhengyue/go-web-base/platform/web/httpx"
	"github.com/hezhengyue/go-web-base/platform/web/routes"
	"github.com/hezhengyue/go-web-base/platform/web/taskview"
	"github.com/hezhengyue/go-web-base/webui/components"
)

const defaultPageSize = 20

func parsePageSize(raw string) int {
	switch strings.TrimSpace(raw) {
	case "10":
		return 10
	case "20":
		return 20
	case "50":
		return 50
	case "100":
		return 100
	default:
		return defaultPageSize
	}
}

// Handler serves /admin/tasks.
type Handler struct {
	tasks *taskcenter.Manager
	log   *slog.Logger
}

// New builds the task center view handler.
func New(tasks *taskcenter.Manager, log *slog.Logger) *Handler {
	return &Handler{tasks: tasks, log: log}
}

// Routes returns the task center sub-router. Authentication is enforced by the
// app route table; every query still scopes by session UserID.
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /admin/tasks", h.list)
	mux.HandleFunc("GET /admin/tasks/{id}", h.detail)
	mux.HandleFunc("GET /admin/tasks/{id}/state", h.state)
	mux.HandleFunc("GET /admin/tasks/{id}/events", h.events)
	mux.HandleFunc("POST /admin/tasks/{id}/cancel", h.cancel)
	mux.HandleFunc("POST /admin/tasks/{id}/delete", h.delete)
	return mux
}

// ListView is the task history list input.
type ListView struct {
	Items      []taskcenter.Snapshot
	Q          string
	Status     string
	Page       int
	PageSize   int
	TotalPages int
	Total      int
	CSRF       string
	Query      map[string][]string
	Next       string
	CanWrite   bool
}

// DetailView is the task detail page input.
type DetailView struct {
	Task      taskcenter.Snapshot
	Events    []taskcenter.Event
	CSRF      string
	Next      string
	CancelURL string
	StateURL  string
	HasCancel bool
	DeleteURL string
	CanWrite  bool
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	s := ctxutil.Session(r.Context())
	values := r.URL.Query()
	q := strings.TrimSpace(values.Get("q"))
	status := strings.TrimSpace(values.Get("status"))
	if status != "" && !taskcenter.Status(status).Valid() {
		status = ""
	}
	pageSize := parsePageSize(values.Get("page_size"))
	query := make(map[string][]string)
	if q != "" {
		query["q"] = []string{q}
	}
	if status != "" {
		query["status"] = []string{status}
	}
	// 任务中心当前只提供当前登录用户自己的任务，任何人（包括超级管理员）
	// 都不能通过改参数查看别人的任务。
	items, total, err := h.tasks.List(r.Context(), taskcenter.ListFilter{
		OwnerID: s.UserID, Status: taskcenter.Status(status), Query: q,
		Limit: pageSize, Offset: 0,
	})
	if err != nil {
		h.log.Error("list tasks", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages < 1 {
		totalPages = 1
	}
	page := components.ParsePage(values.Get("page"), totalPages)
	if page > 1 {
		items, total, err = h.tasks.List(r.Context(), taskcenter.ListFilter{
			OwnerID: s.UserID, Status: taskcenter.Status(status), Query: q,
			Limit: pageSize, Offset: (page - 1) * pageSize,
		})
		if err != nil {
			h.log.Error("list tasks page", "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
			return
		}
	}
	nextValues := url.Values{}
	if q != "" {
		nextValues.Set("q", q)
	}
	if status != "" {
		nextValues.Set("status", status)
	}
	nextValues.Set("page", strconv.Itoa(page))
	nextValues.Set("page_size", strconv.Itoa(pageSize))
	canWrite := s.HasPermission(rbac.PermTasksWrite)
	view := ListView{
		Items: items, Q: q, Status: status, Page: page, PageSize: pageSize,
		TotalPages: totalPages, Total: total, CSRF: s.CSRF, Query: query,
		Next: "/admin/tasks?" + nextValues.Encode(), CanWrite: canWrite,
	}
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page("任务中心", r.URL.Path, s, List(view))); err != nil {
		h.log.Error("render tasks", "error", err)
	}
}

func (h *Handler) detail(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	s := ctxutil.Session(r.Context())
	id := r.PathValue("id")
	snap, err := h.tasks.Get(r.Context(), id, s.UserID)
	if err != nil {
		if errors.Is(err, taskcenter.ErrNotFound) {
			httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
			return
		}
		h.log.Error("get task", "id", id, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	events, err := h.tasks.Events(r.Context(), id, s.UserID)
	if err != nil {
		h.log.Error("list task events", "id", id, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	base := "/admin/tasks/" + url.PathEscape(id)
	canWrite := s.HasPermission(rbac.PermTasksWrite)
	view := DetailView{
		Task: snap, Events: events, CSRF: s.CSRF,
		Next:      base,
		StateURL:  base + "/state",
		DeleteURL: base + "/delete",
		CanWrite:  canWrite,
	}
	if canWrite {
		view.CancelURL = base + "/cancel?next=" + url.QueryEscape(base)
		view.HasCancel = snap.Status.CanCancel()
	}
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page("任务详情", r.URL.Path, s, Detail(view))); err != nil {
		h.log.Error("render task detail", "error", err)
	}
}

func (h *Handler) state(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
		return
	}
	s := ctxutil.Session(r.Context())
	snap, err := h.tasks.Get(r.Context(), r.PathValue("id"), s.UserID)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
		return
	}
	writeJSON(w, h.log, "task state", taskview.ToSnapshot(snap))
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
		return
	}
	s := ctxutil.Session(r.Context())
	events, err := h.tasks.Events(r.Context(), r.PathValue("id"), s.UserID)
	if err != nil {
		if errors.Is(err, taskcenter.ErrNotFound) {
			httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
			return
		}
		h.log.Error("list task events", "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	if events == nil {
		events = []taskcenter.Event{}
	}
	writeJSON(w, h.log, "task events", events)
}

func (h *Handler) cancel(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	s := ctxutil.Session(r.Context())
	id := r.PathValue("id")
	next := safeNext(r.FormValue("next"), r.URL.Query().Get("next"), "/admin/tasks/"+url.PathEscape(id))
	_, err := h.tasks.RequestCancel(r.Context(), id, s.UserID, "用户取消任务")
	if err != nil {
		switch {
		case errors.Is(err, taskcenter.ErrNotFound):
			httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
		case errors.Is(err, taskcenter.ErrFinished):
			httpx.Error(w, r, http.StatusConflict, "任务已结束，无法取消")
		case errors.Is(err, taskcenter.ErrNotCancellable):
			httpx.Error(w, r, http.StatusConflict, "任务当前状态不可取消")
		default:
			h.log.Error("cancel task", "id", id, "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		}
		return
	}
	flash.Set(w, "task_cancel_requested", s.SecureCookie)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	s := ctxutil.Session(r.Context())
	id := r.PathValue("id")
	if err := h.tasks.Delete(r.Context(), id, s.UserID); err != nil {
		switch {
		case errors.Is(err, taskcenter.ErrNotFound):
			httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
		case errors.Is(err, taskcenter.ErrActive):
			httpx.Error(w, r, http.StatusConflict, "任务尚未结束，不能删除")
		default:
			h.log.Error("delete task", "id", id, "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		}
		return
	}
	flash.Set(w, "task_deleted", s.SecureCookie)
	http.Redirect(w, r, "/admin/tasks", http.StatusSeeOther)
}

func writeJSON(w http.ResponseWriter, log *slog.Logger, label string, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Error("write "+label, "error", err)
	}
}

// safeNext 只接受以 /admin/ 开头的站内相对路径，挡住 //evil.example 之类的
// 开放重定向，同时避免 CRLF 与反斜杠被浏览器误解析。
func safeNext(candidates ...string) string {
	fallback := "/admin/tasks"
	if len(candidates) > 0 {
		fallback = candidates[len(candidates)-1]
	}
	for _, raw := range candidates[:len(candidates)-1] {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.ContainsAny(raw, "\\\r\n") {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.IsAbs() || u.Host != "" {
			continue
		}
		if strings.HasPrefix(raw, "/admin/") && !strings.HasPrefix(raw, "//") {
			return raw
		}
	}
	return fallback
}
