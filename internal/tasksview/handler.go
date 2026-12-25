// Package tasksview serves the task center history list, detail, events and
// cancel actions. Ordinary users only see and cancel their own tasks;
// super-admins can read all tasks but can only cancel their own tasks.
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
	"github.com/hezhengyue/go-web-base/platform/session"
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

// Routes returns the task center sub-router. Authentication and module
// permissions are enforced by the app route table; task ownership for writes
// is enforced by taskcenter.
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /admin/tasks", h.list)
	mux.HandleFunc("GET /admin/tasks/{id}", h.detail)
	mux.HandleFunc("GET /admin/tasks/{id}/state", h.state)
	mux.HandleFunc("GET /admin/tasks/{id}/events", h.events)
	mux.HandleFunc("POST /admin/tasks/{id}/cancel", h.cancel)
	return mux
}

// ListView is the task history list input.
type ListView struct {
	Items         []taskcenter.Snapshot
	Q             string
	Status        string
	Type          string
	Owner         string
	Scope         string
	IsAdmin       bool
	CurrentUserID int64
	Page          int
	PageSize      int
	TotalPages    int
	Total         int
	CSRF          string
	Query         map[string][]string
	Next          string
	ScopeAllURL   string
	ScopeMineURL  string
	ResetHref     string
	CanWrite      bool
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
	CanWrite  bool
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	s := ctxutil.Session(r.Context())
	isAdmin := s.IsAdmin()
	values := r.URL.Query()
	q := strings.TrimSpace(values.Get("q"))
	status := strings.TrimSpace(values.Get("status"))
	if status != "" && !taskcenter.Status(status).Valid() {
		status = ""
	}
	typeFilter := strings.TrimSpace(values.Get("type"))
	owner := ""
	scope := "mine"
	if isAdmin {
		owner = strings.TrimSpace(values.Get("owner"))
		scope = strings.TrimSpace(values.Get("scope"))
		if scope != "mine" {
			scope = "all"
		}
	}
	pageSize := parsePageSize(values.Get("page_size"))
	baseFilter := taskcenter.ListFilter{
		OwnerName: owner, Type: typeFilter, Status: taskcenter.Status(status), Query: q,
		Limit: pageSize,
	}
	// 普通用户始终由服务端固定为当前账号；只有超级管理员可以看全部任务，
	// 并且取消/删除仍只能操作自己的任务。
	if !isAdmin || scope == "mine" {
		baseFilter.OwnerID = s.UserID
	}
	items, total, err := h.tasks.List(r.Context(), baseFilter)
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
		pageFilter := baseFilter
		pageFilter.Offset = (page - 1) * pageSize
		items, total, err = h.tasks.List(r.Context(), pageFilter)
		if err != nil {
			h.log.Error("list tasks page", "error", err)
			httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
			return
		}
	}
	query := make(map[string][]string)
	if q != "" {
		query["q"] = []string{q}
	}
	if status != "" {
		query["status"] = []string{status}
	}
	if typeFilter != "" {
		query["type"] = []string{typeFilter}
	}
	if isAdmin {
		query["scope"] = []string{scope}
		if owner != "" {
			query["owner"] = []string{owner}
		}
	}
	baseValues := url.Values{}
	for k, vs := range query {
		for _, v := range vs {
			baseValues.Add(k, v)
		}
	}
	nextValues := cloneValues(baseValues)
	nextValues.Set("page", strconv.Itoa(page))
	nextValues.Set("page_size", strconv.Itoa(pageSize))
	view := ListView{
		Items: items, Q: q, Status: status, Type: typeFilter, Owner: owner, Scope: scope,
		IsAdmin: isAdmin, CurrentUserID: s.UserID,
		Page: page, PageSize: pageSize, TotalPages: totalPages, Total: total,
		CSRF: s.CSRF, Query: query, Next: "/admin/tasks?" + nextValues.Encode(),
		ResetHref: "/admin/tasks",
		CanWrite:  s.HasPermission(rbac.PermTasksWrite),
	}
	if isAdmin {
		allValues := cloneValues(baseValues)
		allValues.Set("scope", "all")
		mineValues := cloneValues(baseValues)
		mineValues.Set("scope", "mine")
		view.ScopeAllURL = "/admin/tasks?" + allValues.Encode()
		view.ScopeMineURL = "/admin/tasks?" + mineValues.Encode()
		if scope == "mine" {
			view.ResetHref = "/admin/tasks?scope=mine"
		}
	}
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page("任务中心", r.URL.Path, s, List(view))); err != nil {
		h.log.Error("render tasks", "error", err)
	}
}

func cloneValues(in url.Values) url.Values {
	out := url.Values{}
	for k, vs := range in {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

// getTask 按当前会话选择读取范围：超级管理员可只读任意任务，普通用户
// 只能读取自己的任务。写操作仍统一调用带 ownerID 的应用层接口。
func (h *Handler) getTask(r *http.Request, s session.SessionInfo, id string) (taskcenter.Snapshot, error) {
	if s.IsAdmin() {
		return h.tasks.GetAny(r.Context(), id)
	}
	return h.tasks.Get(r.Context(), id, s.UserID)
}

func (h *Handler) getEvents(r *http.Request, s session.SessionInfo, id string) ([]taskcenter.Event, error) {
	if s.IsAdmin() {
		return h.tasks.EventsAny(r.Context(), id)
	}
	return h.tasks.Events(r.Context(), id, s.UserID)
}

func (h *Handler) detail(w http.ResponseWriter, r *http.Request) {
	if h.tasks == nil {
		httpx.Error(w, r, http.StatusServiceUnavailable, "任务中心未初始化")
		return
	}
	s := ctxutil.Session(r.Context())
	id := r.PathValue("id")
	snap, err := h.getTask(r, s, id)
	if err != nil {
		if errors.Is(err, taskcenter.ErrNotFound) {
			httpx.Error(w, r, http.StatusNotFound, "任务不存在或已失效")
			return
		}
		h.log.Error("get task", "id", id, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	events, err := h.getEvents(r, s, id)
	if err != nil {
		h.log.Error("list task events", "id", id, "error", err)
		httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
		return
	}
	base := "/admin/tasks/" + url.PathEscape(id)
	// 操作权限始终绑定任务所有权：即使是超级管理员查看他人任务，也只能查看。
	canOperate := snap.OwnerID == s.UserID && s.HasPermission(rbac.PermTasksWrite)
	view := DetailView{
		Task: snap, Events: events, CSRF: s.CSRF,
		Next:     base,
		StateURL: base + "/state",
		CanWrite: canOperate,
	}
	if canOperate {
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
	snap, err := h.getTask(r, s, r.PathValue("id"))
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
	events, err := h.getEvents(r, s, r.PathValue("id"))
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
	// 取消始终按当前登录用户 ID 校验所有权：超级管理员不能取消别人的任务。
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
