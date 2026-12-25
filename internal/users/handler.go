package users

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/dberr"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/session"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/applayout"
	"github.com/hezhengyue/go-web-base/platform/web/flash"
	"github.com/hezhengyue/go-web-base/platform/web/httpx"
	"github.com/hezhengyue/go-web-base/platform/web/routes"
	"github.com/hezhengyue/go-web-base/platform/worker"
	"github.com/hezhengyue/go-web-base/webui/components"
)

const defaultPageSize = 10

func parsePageSize(raw string) int {
	switch raw {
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

// Handler owns user, role and self-service password routes.
type Handler struct {
	db  *sql.DB
	q   *store.Queries
	sm  *session.Manager
	rec *audit.Recorder
	cfg config.Config
	log *slog.Logger

	// 批量导入依赖：任务中心、邮件投递器、设置缓存、后台 worker 生命周期。
	// 都由 app 注入，缺任意一个时导入入口会明确报错，而不是退化成"悄悄不工作"。
	tasks    *taskcenter.Manager
	workers  worker.Runner
	settings *settings.Store
}

// New builds the users handler. All dependencies are required at construction
// time: there is no With* phase that leaves a half-initialized handler able to
// serve requests and only report "not enabled" at runtime.
func New(db *sql.DB, q *store.Queries, sm *session.Manager, rec *audit.Recorder,
	cfg config.Config, log *slog.Logger, tm *taskcenter.Manager, workers worker.Runner,
	st *settings.Store) *Handler {
	if tm == nil || workers == nil || st == nil || q == nil || sm == nil || rec == nil || db == nil || log == nil {
		panic("users.New: 缺少必需依赖，必须由 app 一次性注入")
	}
	return &Handler{
		db: db, q: q, sm: sm, rec: rec, cfg: cfg, log: log,
		tasks: tm, workers: workers, settings: st,
	}
}

// Routes returns the users sub-router.
//
// 权限只有模块级的 read/write：用户管理下的建号、改资料、启停、重置密码、
// 分配角色都属于 users:write；角色与权限由 roles:read / roles:write 控制，
// 非超级管理员的服务层授权范围由 roles_service 按 Covers 限制。
func (h *Handler) Routes() *routes.Mux {
	mux := routes.New()
	mux.HandleFunc("GET /admin/users", h.list)
	mux.HandleFunc("GET /admin/users/export", h.exportUsers)
	mux.HandleFunc("GET /admin/users/import", h.importForm)
	mux.HandleFunc("GET /admin/users/import/template", h.importTemplate)
	mux.HandleFunc("POST /admin/users/import", h.importStart)
	mux.HandleFunc("GET /admin/users/import/state", h.importState)
	mux.HandleFunc("GET /admin/users/new", h.newForm)
	mux.HandleFunc("POST /admin/users", h.create)
	mux.HandleFunc("POST /admin/users/batch", h.batch)
	mux.HandleFunc("GET /admin/users/{id}/edit", h.editForm)
	mux.HandleFunc("POST /admin/users/{id}/edit", h.updateProfile)
	mux.HandleFunc("GET /admin/users/{id}/password", h.resetForm)
	mux.HandleFunc("GET /admin/users/{id}/password/dialog", h.resetDialog)
	mux.HandleFunc("POST /admin/users/{id}/password", h.resetPassword)
	mux.HandleFunc("POST /admin/users/{id}/status", h.setStatus)
	mux.HandleFunc("POST /admin/users/{id}/delete", h.deleteUser)
	mux.HandleFunc("POST /admin/users/{id}/unlock", h.unlock)
	mux.HandleFunc("GET /admin/users/{id}/roles", h.rolesForm)
	mux.HandleFunc("GET /admin/users/{id}/roles/dialog", h.rolesDialog)
	mux.HandleFunc("POST /admin/users/{id}/roles", h.setRole)
	mux.HandleFunc("GET /admin/roles", h.roleList)
	mux.HandleFunc("GET /admin/roles/new", h.roleNew)
	mux.HandleFunc("POST /admin/roles", h.roleCreate)
	mux.HandleFunc("GET /admin/roles/{id}", h.roleEdit)
	mux.HandleFunc("POST /admin/roles/{id}", h.roleUpdate)
	mux.HandleFunc("POST /admin/roles/{id}/delete", h.roleDelete)
	mux.HandleFunc("GET /account", h.account)
	mux.HandleFunc("POST /account/password", h.changePassword)
	return mux
}

// actor 把会话与请求信息打包成服务层的授权主体。
func (h *Handler) actor(r *http.Request) Actor {
	s := ctxutil.Session(r.Context())
	return Actor{
		ID: s.UserID, Name: s.Username,
		IP: ctxutil.ClientIP(r.Context()), UserAgent: r.UserAgent(),
		RequestID: ctxutil.RequestID(r.Context()),
		Role:      s.RoleCode(), Permissions: s.Permissions,
	}
}

func (h *Handler) page(w http.ResponseWriter, r *http.Request, title string, view templ.Component) {
	s := ctxutil.Session(r.Context())
	if err := httpx.RenderOr500(w, r, http.StatusOK, applayout.Page(title, r.URL.Path, s, view)); err != nil {
		h.log.Error("render page", "title", title, "error", err)
	}
}

// assignableRoles 返回当前操作者可以分配的角色。超级管理员拿到全部；普通
// 管理员只拿到"现有且每一项权限都不超过自己"的角色 —— 与服务层
// assignableRole 的 Covers 判断一致，避免下拉框里出现选了也保存不了的项。
func (h *Handler) assignableRoles(r *http.Request) ([]store.Role, error) {
	a := h.actor(r)
	all, err := h.q.ListRoles(r.Context())
	if err != nil {
		return nil, err
	}
	if a.IsAdmin() {
		return all, nil
	}
	out := make([]store.Role, 0, len(all))
	for _, role := range all {
		if role.Code == rbac.SystemAdminCode {
			continue
		}
		rows, err := h.q.ListRolePermissions(r.Context(), role.ID)
		if err != nil {
			return nil, err
		}
		perms := make([]string, 0, len(rows))
		for _, row := range rows {
			perms = append(perms, row.Permission)
		}
		if rbac.Covers(a.Permissions, perms) {
			out = append(out, role)
		}
	}
	return out, nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	values := r.URL.Query()
	keyword, status := values.Get("q"), values.Get("status")
	ps := parsePageSize(values.Get("page_size"))
	count, err := h.q.CountUsersFiltered(r.Context(), store.CountUsersFilteredParams{Q: keyword, Status: status})
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	totalPages := int((count + int64(ps) - 1) / int64(ps))
	if totalPages < 1 {
		totalPages = 1
	}
	page := components.ParsePage(values.Get("page"), totalPages)
	rows, err := h.q.ListUsersFiltered(r.Context(), store.ListUsersFilteredParams{
		Q: keyword, Status: status, Limit: int64(ps), Offset: int64((page - 1) * ps),
	})
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	a := h.actor(r)
	s := ctxutil.Session(r.Context())
	h.page(w, r, "用户管理", List(rows, s.CSRF, keyword, status, ps, page, totalPages, count,
		a.Can(rbac.PermUsersWrite), a.ID))
}

func (h *Handler) newForm(w http.ResponseWriter, r *http.Request) {
	roles, err := h.assignableRoles(r)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "新建用户", NewUser(ctxutil.Session(r.Context()).CSRF, roles, ""))
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	if _, err := CreateUserTx(r.Context(), h.db, h.q, h.log, CreateUserInput{
		Username: r.PostFormValue("username"), DisplayName: r.PostFormValue("display_name"),
		Email:    r.PostFormValue("email"),
		Password: r.PostFormValue("password"), RoleID: formRoleID(r),
		// 复选框默认勾选；不勾选时浏览器不提交该字段，按「长期密码」处理。
		SkipFirstLoginChange: r.PostFormValue("must_change") != "1",
		Actor:                h.actor(r),
	}); err != nil {
		h.writeError(w, r, err)
		return
	}
	if r.PostFormValue("must_change") == "1" {
		h.flash(w, r, "user_created")
	} else {
		h.flash(w, r, "user_created_no_change")
	}
	h.redirectAfterWrite(w, r, "/admin/users")
}

func (h *Handler) editForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	// 读页面同样受目标账号保护：普通管理员打不开超级管理员的编辑/重置/
	// 角色页面，而不是等提交后才吃 403。
	if _, err := guardTarget(r.Context(), h.q, h.actor(r), id); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.page(w, r, "编辑用户", EditProfile(ctxutil.Session(r.Context()).CSRF, id, user.Username, user.DisplayName, user.Email, ""))
}

func (h *Handler) updateProfile(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := UpdateProfileTx(r.Context(), h.db, h.q, h.log, id,
		r.PostFormValue("display_name"), r.PostFormValue("email"), h.actor(r)); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.flash(w, r, "profile_saved")
	h.redirectAfterWrite(w, r, "/admin/users")
}

func (h *Handler) setStatus(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := SetStatusTx(r.Context(), h.db, h.q, h.log, id,
		r.PostFormValue("next_status"), h.actor(r)); err != nil {
		h.actionError(w, r, err)
		return
	}
	// Preserve the current search condition and page number.
	v := url.Values{}
	v.Set("q", r.PostFormValue("q"))
	v.Set("status", r.PostFormValue("status"))
	v.Set("page", r.PostFormValue("page"))
	if ps := r.PostFormValue("page_size"); ps != "" {
		v.Set("page_size", ps)
	}
	h.flash(w, r, "status_saved")
	h.redirectAfterWrite(w, r, "/admin/users?"+v.Encode())
}

// deleteUser 删除账号。不可恢复，所以模板侧走 data-confirm 二次确认；
// 失败直接弹红色 Toast，成功后回原列表并保留筛选条件与页码。
func (h *Handler) deleteUser(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := DeleteUserTx(r.Context(), h.db, h.q, h.log, id, h.actor(r)); err != nil {
		h.actionError(w, r, err)
		return
	}
	v := url.Values{}
	v.Set("q", r.PostFormValue("q"))
	v.Set("status", r.PostFormValue("status"))
	v.Set("page", r.PostFormValue("page"))
	if ps := r.PostFormValue("page_size"); ps != "" {
		v.Set("page_size", ps)
	}
	h.flash(w, r, "user_deleted")
	h.redirectAfterWrite(w, r, "/admin/users?"+v.Encode())
}

// batch 处理用户列表底部的批量启用、停用和删除。
func (h *Handler) batch(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	rawIDs := r.PostForm["ids"]
	ids := make([]int64, 0, len(rawIDs))
	for _, raw := range rawIDs {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 {
			h.actionError(w, r, fmt.Errorf("%w：账号编号不合法", ErrInvalidInput))
			return
		}
		ids = append(ids, id)
	}
	action := r.PostFormValue("batch_action")
	if action == "" {
		action = r.PostFormValue("action")
	}
	if _, err := BatchUsers(r.Context(), h.db, h.q, h.log, ids, action, h.actor(r)); err != nil {
		h.actionError(w, r, err)
		return
	}
	code := "users_batch_enabled"
	if action == "disable" {
		code = "users_batch_disabled"
	} else if action == "delete" {
		code = "users_batch_deleted"
	}
	h.flash(w, r, code)
	v := url.Values{}
	for _, key := range []string{"q", "status", "page", "page_size"} {
		if val := r.PostFormValue(key); val != "" {
			v.Set(key, val)
		}
	}
	target := "/admin/users"
	if encoded := v.Encode(); encoded != "" {
		target += "?" + encoded
	}
	h.redirectAfterWrite(w, r, target)
}

// unlock 清除登录锁定，不修改密码。HTMX 请求回 HX-Redirect + Toast。
func (h *Handler) unlock(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := UnlockUserTx(r.Context(), h.db, h.q, h.log, id, h.actor(r)); err != nil {
		h.actionError(w, r, err)
		return
	}
	h.flash(w, r, "user_unlocked")
	v := url.Values{}
	v.Set("q", r.PostFormValue("q"))
	v.Set("status", r.PostFormValue("status"))
	v.Set("page", r.PostFormValue("page"))
	if ps := r.PostFormValue("page_size"); ps != "" {
		v.Set("page_size", ps)
	}
	h.redirectAfterWrite(w, r, "/admin/users?"+v.Encode())
}

func (h *Handler) rolesForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if _, err := guardTarget(r.Context(), h.q, h.actor(r), id); err != nil {
		h.writeError(w, r, err)
		return
	}
	roles, err := h.assignableRoles(r)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	assigned, err := h.q.ListRolesForUser(r.Context(), id)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	var current int64
	if len(assigned) > 0 {
		current = assigned[0].ID
	}
	h.page(w, r, "分配角色", EditRole(ctxutil.Session(r.Context()).CSRF, id, user.Username, roles, current, ""))
}

// rolesDialog 只渲染修改角色的弹框内容。
func (h *Handler) rolesDialog(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if _, err := guardTarget(r.Context(), h.q, h.actor(r), id); err != nil {
		h.writeError(w, r, err)
		return
	}
	roles, err := h.assignableRoles(r)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	assigned, err := h.q.ListRolesForUser(r.Context(), id)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	var current int64
	if len(assigned) > 0 {
		current = assigned[0].ID
	}
	view := RoleDialog(ctxutil.Session(r.Context()).CSRF, id, user.Username, roles, current)
	if err := httpx.RenderOr500(w, r, http.StatusOK, view); err != nil {
		h.log.Error("render roles dialog", "error", err)
	}
}

func (h *Handler) setRole(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := SetRoleTx(r.Context(), h.db, h.q, h.log, id, formRoleID(r), h.actor(r)); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.flash(w, r, "role_assigned")
	h.redirectAfterWrite(w, r, "/admin/users")
}

func (h *Handler) resetForm(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if _, err := guardTarget(r.Context(), h.q, h.actor(r), id); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.page(w, r, "重置密码", ResetPassword(ctxutil.Session(r.Context()).CSRF, id, user.Username, ""))
}

// resetDialog 只渲染弹框内容，由列表页 hx-get 到 #dialog-slot。
func (h *Handler) resetDialog(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	user, err := h.q.GetUserByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if _, err := guardTarget(r.Context(), h.q, h.actor(r), id); err != nil {
		h.writeError(w, r, err)
		return
	}
	view := ResetPasswordDialog(ctxutil.Session(r.Context()).CSRF, id, user.Username)
	if err := httpx.RenderOr500(w, r, http.StatusOK, view); err != nil {
		h.log.Error("render reset dialog", "error", err)
	}
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// 勾选框语义：勾了才强制下次登录改密（当作临时密码），不勾就是长期密码。
	forceChange := r.PostFormValue("must_change") != ""
	if err := ResetPasswordTx(r.Context(), h.db, h.q, h.log, id,
		r.PostFormValue("password"), forceChange, h.actor(r)); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.flash(w, r, "password_reset")
	h.redirectAfterWrite(w, r, "/admin/users")
}

func (h *Handler) roleList(w http.ResponseWriter, r *http.Request) {
	roles, err := h.q.ListRoles(r.Context())
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	perms := make(map[int64][]string, len(roles))
	for _, role := range roles {
		rows, err := h.q.ListRolePermissions(r.Context(), role.ID)
		if err != nil {
			h.backendError(w, r, err)
			return
		}
		for _, row := range rows {
			perms[role.ID] = append(perms[role.ID], row.Permission)
		}
	}
	s := ctxutil.Session(r.Context())
	h.page(w, r, "角色与权限", RoleList(roles, perms, s.HasPermission(rbac.PermRolesWrite)))
}

// levelsFromForm 读取「模块 → 无/只读/管理」三选一的提交值。
func levelsFromForm(r *http.Request) map[string]string {
	out := make(map[string]string, len(rbac.Modules()))
	for _, m := range rbac.Modules() {
		out[m.Key] = r.PostFormValue("level:" + m.Key)
	}
	return out
}

func (h *Handler) roleNew(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, "新建角色", RoleNew(ctxutil.Session(r.Context()).CSRF, rbac.Modules(), ""))
}

func (h *Handler) roleCreate(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	perms, err := rbac.PermissionsFromLevels(levelsFromForm(r))
	if err != nil {
		h.writeError(w, r, fmt.Errorf("%w：%v", ErrInvalidInput, err))
		return
	}
	if _, err := CreateRoleTx(r.Context(), h.db, h.q, h.log, RoleInput{
		Name:        r.PostFormValue("name"),
		Description: r.PostFormValue("description"), Permissions: perms,
		Actor: h.actor(r),
	}); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.flash(w, r, "role_created")
	h.redirectAfterWrite(w, r, "/admin/roles")
}

func (h *Handler) roleEdit(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	role, err := h.q.GetRoleByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	perms, err := h.q.ListRolePermissions(r.Context(), id)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	// 超级管理员在运行期拥有代码里注册的全部权限（UserPermissions 对系统角色
	// 直接返回全量），但库里通常只存了内置那几条。详情页要与实际生效一致，
	// 否则以后新增模块时界面会显示「无权限」，误导配置者。
	assigned := make([]string, 0, len(perms))
	if rbac.IsSystemRole(role.Code) {
		assigned = append(assigned, rbac.Codes()...)
	} else {
		for _, p := range perms {
			assigned = append(assigned, p.Permission)
		}
	}
	inUse, err := h.q.CountRoleUsers(r.Context(), id)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	s := ctxutil.Session(r.Context())
	h.page(w, r, "角色详情", RoleEdit(s.CSRF, role, assigned, rbac.Modules(), inUse, "", s.HasPermission(rbac.PermRolesWrite)))
}

func (h *Handler) roleUpdate(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	perms, err := rbac.PermissionsFromLevels(levelsFromForm(r))
	if err != nil {
		h.writeError(w, r, fmt.Errorf("%w：%v", ErrInvalidInput, err))
		return
	}
	// 名称创建后不可修改：一律以库里的名称为准，表单里即使夹带了别的名字
	// 也不会被采纳（服务层还会再校验一次）。
	role, err := h.q.GetRoleByID(r.Context(), id)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := UpdateRoleTx(r.Context(), h.db, h.q, h.log, id, RoleInput{
		Name: role.Name, Description: r.PostFormValue("description"),
		Permissions: perms,
		Actor:       h.actor(r),
	}); err != nil {
		h.writeError(w, r, err)
		return
	}
	h.flash(w, r, "role_saved")
	h.redirectAfterWrite(w, r, fmt.Sprintf("/admin/roles/%d", id))
}

func (h *Handler) roleDelete(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	id, err := pathID(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err := DeleteRoleTx(r.Context(), h.db, h.q, h.log, id, h.actor(r)); err != nil {
		h.actionError(w, r, err)
		return
	}
	h.flash(w, r, "role_deleted")
	h.redirectAfterWrite(w, r, "/admin/roles")
}

// account 渲染个人中心：账号信息 + 修改密码。
// 角色展示的是角色名称（而不是内部代码），与用户管理里的显示保持一致。
func (h *Handler) account(w http.ResponseWriter, r *http.Request) {
	s := ctxutil.Session(r.Context())
	roleNames, err := h.roleNames(r, s.Roles)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	logins, err := h.q.ListRecentLoginsByActor(r.Context(), s.Username)
	if err != nil {
		h.backendError(w, r, err)
		return
	}
	h.page(w, r, "个人中心", Account(
		s.CSRF, s.Username, s.DisplayName, roleNames, logins,
		s.MustChangePassword, "",
	))
}

// roleNames 把角色代码翻译成角色名称。角色被删掉或改名时名称以库里为准，
// 查不到就退回代码本身，界面上不会出现空白。
func (h *Handler) roleNames(r *http.Request, codes []string) ([]string, error) {
	if len(codes) == 0 {
		return nil, nil
	}
	roles, err := h.q.ListRoles(r.Context())
	if err != nil {
		return nil, err
	}
	byCode := make(map[string]string, len(roles))
	for _, role := range roles {
		byCode[role.Code] = role.Name
	}
	out := make([]string, 0, len(codes))
	for _, code := range codes {
		if name, ok := byCode[code]; ok && name != "" {
			out = append(out, name)
			continue
		}
		out = append(out, code)
	}
	return out, nil
}

func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	if !httpx.ParseForm(w, r) {
		return
	}
	s := ctxutil.Session(r.Context())
	// 两次输入不一致在本地就能判定，不必让 bcrypt 与事务白跑一趟。
	if r.PostFormValue("new_password") != r.PostFormValue("new_password_confirm") {
		h.writeError(w, r, ErrPasswordMismatch)
		return
	}
	token, _, err := ChangePasswordTx(r.Context(), h.db, h.q, h.log, s.UserID,
		r.PostFormValue("current_password"), r.PostFormValue("new_password"),
		ctxutil.ClientIP(r.Context()), r.UserAgent(), h.sm)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.sm.SetCookie(w, token)
	h.flash(w, r, "password_changed")
	h.redirectAfterWrite(w, r, "/account")
}

// flash 写一条一次性成功提示：下一次页面渲染时展示一次，刷新后不再出现。
func (h *Handler) flash(w http.ResponseWriter, r *http.Request, code string) {
	flash.Set(w, code, ctxutil.Session(r.Context()).SecureCookie)
}

// redirectAfterWrite completes a successful mutation. An htmx request must
// not follow a 303 and swap a whole document into #form-errors; HX-Redirect
// performs a full-page navigation instead.
func (h *Handler) redirectAfterWrite(w http.ResponseWriter, r *http.Request, target string) {
	if httpx.IsHTMX(r) {
		w.Header().Set("HX-Redirect", target)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func pathID(r *http.Request) (int64, error) {
	return strconv.ParseInt(r.PathValue("id"), 10, 64)
}

// formRoleID 读取表单里的角色主键。空值表示"暂不分配/不分配"；无法解析时返回
// -1，让服务层按「角色不存在」拒绝，而不是静默把账号的角色清空。
func formRoleID(r *http.Request) int64 {
	raw := strings.TrimSpace(r.PostFormValue("role_id"))
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return -1
	}
	return id
}

func (h *Handler) backendError(w http.ResponseWriter, r *http.Request, err error) {
	h.log.Error("database error", "error", err, "path", r.URL.Path)
	httpx.Error(w, r, http.StatusServiceUnavailable, "服务暂时不可用，请稍后重试")
}

// describeError 把服务层错误翻译成 HTTP 状态和可读文案；ok=false 表示应当
// 走 503/404 分支，而不是展示业务错误。
func describeError(err error) (int, string, bool) {
	switch {
	case errors.Is(err, ErrDuplicateUsername):
		return http.StatusBadRequest, "用户名已存在，请换一个", true
	case errors.Is(err, ErrDuplicateEmail):
		return http.StatusBadRequest, "该邮箱已被其他账号使用", true
	case errors.Is(err, ErrDuplicateRoleName):
		return http.StatusBadRequest, "角色名称已存在，请换一个", true
	case errors.Is(err, ErrUnknownRole):
		return http.StatusBadRequest, err.Error(), true
	case errors.Is(err, ErrInvalidPassword):
		return http.StatusBadRequest, "当前密码不正确", true
	// 越权失败一律 403，并给出可读原因（不暴露目标账号的权限清单）。
	case errors.Is(err, ErrForbidden):
		return http.StatusForbidden, "权限不足，无法执行该操作", true
	case errors.Is(err, ErrGrantScope), errors.Is(err, ErrSystemRoleAssignment):
		return http.StatusForbidden, err.Error(), true
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrLastAdmin), errors.Is(err, ErrPasswordMismatch),
		errors.Is(err, ErrSystemRole), errors.Is(err, ErrRoleInUse), errors.Is(err, ErrRoleNameImmutable),
		errors.Is(err, ErrDeleteAdmin), errors.Is(err, ErrBatchSuperAdmin):
		return http.StatusBadRequest, err.Error(), true
	case errors.Is(err, ErrUserNotFound), errors.Is(err, ErrRoleNotFound), dberr.IsNotFound(err):
		return http.StatusNotFound, "", false
	default:
		return http.StatusServiceUnavailable, "", false
	}
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status, message, ok := describeError(err)
	if !ok {
		if status == http.StatusNotFound {
			http.NotFound(w, r)
			return
		}
		h.backendError(w, r, err)
		return
	}
	if httpx.IsHTMX(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = components.Errors(message).Render(r.Context(), w)
		return
	}
	httpx.Error(w, r, status, message)
}

// actionError 用于「点一下立即生效」的动作（启停、删除等）：失败不跳页，
// 直接弹红色 Toast；重要错误不自动消失。
func (h *Handler) actionError(w http.ResponseWriter, r *http.Request, err error) {
	status, message, ok := describeError(err)
	if !ok {
		h.backendError(w, r, err)
		return
	}
	if !httpx.IsHTMX(r) {
		httpx.Error(w, r, status, message)
		return
	}
	// 普通失败 5 秒自动消失；最后超管、越权这类需要人工处理的错误常驻。
	duration := 5000
	if errors.Is(err, ErrLastAdmin) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrSystemRole) {
		duration = 0
	}
	httpx.Toast(w, message, "error", duration)
	w.WriteHeader(http.StatusUnprocessableEntity)
}
