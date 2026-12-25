package app

import (
	"fmt"
	"net/http"

	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/web/routes"
)

// guardKind is the access level attached to one route. Declaring it next to
// the pattern (instead of in a separate mux registration block) makes a
// missing permission wrapper impossible to hide.
type guardKind int

const (
	guardPublic     guardKind = iota // 匿名可访问：登录页
	guardAuth                        // 任意已登录用户
	guardPermission                  // 指定权限点（rbac 目录内）
	guardAdmin                       // 仅超级管理员
)

type routeDef struct {
	Pattern    string
	Guard      guardKind
	Permission string
	Module     *routes.Mux
	Handler    http.Handler
}

// RouteGuard is the access level of a business module route registered through
// baseapp. Base's core routes use the same four levels.
type RouteGuard int

const (
	GuardPublic RouteGuard = iota
	GuardAuth
	GuardPermission
	GuardAdmin
)

// RouteSpec is one business route. Handler is mounted directly at Pattern and
// wrapped by the same auth/permission/CSRF/session chain as Base core routes.
type RouteSpec struct {
	Pattern    string
	Guard      RouteGuard
	Permission string
	Handler    http.Handler
}

// businessRouteTable is the single source of truth for patterns AND their
// permission wrappers. Adding a sub-route inside a module without adding it
// here is rejected at startup by validateRouteTable (fail-closed).
func businessRouteTable(authRoutes, usersRoutes, settingsRoutes, auditRoutes, backupRoutes, tasksRoutes *routes.Mux, extra []RouteSpec) []routeDef {
	defs := []routeDef{
		{Pattern: "GET /login", Guard: guardPublic, Module: authRoutes},
		{Pattern: "POST /login", Guard: guardPublic, Module: authRoutes},
		{Pattern: "POST /logout", Guard: guardAuth, Module: authRoutes},

		// 个人中心：当前账号信息与自助改密，任何已登录用户可用。
		{Pattern: "GET /account", Guard: guardAuth, Module: usersRoutes},
		{Pattern: "POST /account/password", Guard: guardAuth, Module: usersRoutes},

		// 用户管理只有两个级别：users:read 看列表，users:write 管建号、
		// 改资料、启停、重置密码、分配角色。跨账号越权由服务层裁决。
		{Pattern: "GET /admin/users", Guard: guardPermission, Permission: rbac.PermUsersRead, Module: usersRoutes},
		{Pattern: "GET /admin/users/export", Guard: guardPermission, Permission: rbac.PermUsersRead, Module: usersRoutes},
		{Pattern: "GET /admin/users/import", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/import/template", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/import/state", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/import", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/new", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/batch", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/{id}/edit", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/{id}/edit", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/{id}/status", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/{id}/delete", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/{id}/unlock", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/{id}/password", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/{id}/password/dialog", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/{id}/password", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/{id}/roles", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "GET /admin/users/{id}/roles/dialog", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},
		{Pattern: "POST /admin/users/{id}/roles", Guard: guardPermission, Permission: rbac.PermUsersWrite, Module: usersRoutes},

		// 角色与权限：roles:read 查看角色与权限定义，roles:write 新建/修改/删除；
		// 非超级管理员的服务层授权范围由 roles_service 按 Covers 限制。
		{Pattern: "GET /admin/roles", Guard: guardPermission, Permission: rbac.PermRolesRead, Module: usersRoutes},
		{Pattern: "GET /admin/roles/new", Guard: guardPermission, Permission: rbac.PermRolesWrite, Module: usersRoutes},
		{Pattern: "POST /admin/roles", Guard: guardPermission, Permission: rbac.PermRolesWrite, Module: usersRoutes},
		{Pattern: "GET /admin/roles/{id}", Guard: guardPermission, Permission: rbac.PermRolesRead, Module: usersRoutes},
		{Pattern: "POST /admin/roles/{id}", Guard: guardPermission, Permission: rbac.PermRolesWrite, Module: usersRoutes},
		{Pattern: "POST /admin/roles/{id}/delete", Guard: guardPermission, Permission: rbac.PermRolesWrite, Module: usersRoutes},

		{Pattern: "GET /admin/audit", Guard: guardPermission, Permission: rbac.PermAuditRead, Module: auditRoutes},
		{Pattern: "GET /admin/audit/export", Guard: guardPermission, Permission: rbac.PermAuditRead, Module: auditRoutes},

		// 系统设置：读权限看表单，写权限才能保存或恢复默认。
		{Pattern: "GET /admin/settings", Guard: guardPermission, Permission: rbac.PermSettingsRead, Module: settingsRoutes},
		{Pattern: "POST /admin/settings", Guard: guardPermission, Permission: rbac.PermSettingsWrite, Module: settingsRoutes},
		{Pattern: "POST /admin/settings/reset", Guard: guardPermission, Permission: rbac.PermSettingsWrite, Module: settingsRoutes},
		{Pattern: "POST /admin/settings/mail/test", Guard: guardPermission, Permission: rbac.PermSettingsWrite, Module: settingsRoutes},

		// 备份含全站数据库与证书：只读可查看/下载，管理才能创建/删除。
		{Pattern: "GET /admin/backups", Guard: guardPermission, Permission: rbac.PermBackupRead, Module: backupRoutes},
		{Pattern: "POST /admin/backups", Guard: guardPermission, Permission: rbac.PermBackupWrite, Module: backupRoutes},
		{Pattern: "GET /admin/backups/state", Guard: guardPermission, Permission: rbac.PermBackupRead, Module: backupRoutes},
		{Pattern: "GET /admin/backups/{name}/download", Guard: guardPermission, Permission: rbac.PermBackupRead, Module: backupRoutes},
		{Pattern: "POST /admin/backups/{name}/delete", Guard: guardPermission, Permission: rbac.PermBackupWrite, Module: backupRoutes},

		// 任务中心：只读可查看自己的任务，管理才能取消/删除；
		// 归属校验仍在任务中心服务层按当前登录用户执行。
		{Pattern: "GET /admin/tasks", Guard: guardPermission, Permission: rbac.PermTasksRead, Module: tasksRoutes},
		{Pattern: "GET /admin/tasks/{id}", Guard: guardPermission, Permission: rbac.PermTasksRead, Module: tasksRoutes},
		{Pattern: "GET /admin/tasks/{id}/state", Guard: guardPermission, Permission: rbac.PermTasksRead, Module: tasksRoutes},
		{Pattern: "GET /admin/tasks/{id}/events", Guard: guardPermission, Permission: rbac.PermTasksRead, Module: tasksRoutes},
		{Pattern: "POST /admin/tasks/{id}/cancel", Guard: guardPermission, Permission: rbac.PermTasksWrite, Module: tasksRoutes},
		{Pattern: "POST /admin/tasks/{id}/delete", Guard: guardPermission, Permission: rbac.PermTasksWrite, Module: tasksRoutes},
	}
	for _, r := range extra {
		g := guardKind(r.Guard)
		defs = append(defs, routeDef{
			Pattern: r.Pattern, Guard: g, Permission: r.Permission, Handler: r.Handler,
		})
	}
	return defs
}

// guards holds the instance-bound middleware wrappers.
type guards struct {
	authOnly  func(http.Handler) http.Handler
	need      func(string, http.Handler) http.Handler
	adminOnly func(http.Handler) http.Handler
}

// validateRouteTable proves that every registered sub-route has a permission
// declaration and vice versa. It runs on every handler assembly, so a missing
// wrapper becomes a startup error instead of an authorization gap.
func validateRouteTable(defs []routeDef, modules []*routes.Mux) error {
	known := make(map[string]bool, len(rbac.Codes()))
	for _, code := range rbac.Codes() {
		known[code] = true
	}
	declared := make(map[string]bool, len(defs))
	for _, d := range defs {
		if d.Pattern == "" || (d.Module == nil && d.Handler == nil) || (d.Module != nil && d.Handler != nil) {
			return fmt.Errorf("路由声明不完整：%v", d)
		}
		if declared[d.Pattern] {
			return fmt.Errorf("路由 %q 被重复声明", d.Pattern)
		}
		declared[d.Pattern] = true
		if d.Module != nil && !d.Module.Has(d.Pattern) {
			return fmt.Errorf("路由 %q 在权限表中声明，但模块并未注册它（拼写错误或已删除的路由）", d.Pattern)
		}
		switch d.Guard {
		case guardPermission:
			if !known[d.Permission] {
				return fmt.Errorf("路由 %q 使用了不在权限目录中的权限点 %q", d.Pattern, d.Permission)
			}
		case guardPublic, guardAuth, guardAdmin:
			if d.Permission != "" {
				return fmt.Errorf("路由 %q 的 guard 与权限点冲突", d.Pattern)
			}
		default:
			return fmt.Errorf("路由 %q 使用了未知的 guard %d", d.Pattern, d.Guard)
		}
	}
	for _, m := range modules {
		if m == nil {
			return fmt.Errorf("模块路由为空")
		}
		seen := make(map[string]bool, len(m.Patterns))
		for _, p := range m.Patterns {
			if seen[p] {
				return fmt.Errorf("模块重复注册路由 %q", p)
			}
			seen[p] = true
			if !declared[p] {
				return fmt.Errorf("路由 %q 已在模块中注册，但权限表没有声明：拒绝启动（防止漏权限包装）", p)
			}
		}
	}
	return nil
}

// registerBusiness builds the business mux from the table. The root redirect
// is the only pattern that is assembled in place (it has no module handler).
func registerBusiness(defs []routeDef, g guards, root http.Handler) (http.Handler, error) {
	modules := make([]*routes.Mux, 0, 5)
	for _, d := range defs {
		if d.Module == nil {
			continue
		}
		found := false
		for _, m := range modules {
			if m == d.Module {
				found = true
				break
			}
		}
		if !found {
			modules = append(modules, d.Module)
		}
	}
	if err := validateRouteTable(defs, modules); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	if err := handlePattern(mux, "GET /{$}", root); err != nil {
		return nil, fmt.Errorf("路由注册失败: %w", err)
	}
	for _, d := range defs {
		var h http.Handler = d.Handler
		if d.Module != nil {
			h = d.Module
		}
		switch d.Guard {
		case guardAuth:
			h = g.authOnly(h)
		case guardPermission:
			h = g.need(d.Permission, h)
		case guardAdmin:
			h = g.adminOnly(h)
		}
		if err := handlePattern(mux, d.Pattern, h); err != nil {
			return nil, fmt.Errorf("路由 %q 注册失败: %w", d.Pattern, err)
		}
	}
	return mux, nil
}

// handlePattern converts ServeMux.Handle's panic on malformed or conflicting
// patterns into a startup error, so a business module typo fails closed instead
// of crashing the process before the listener starts.
func handlePattern(mux *http.ServeMux, pattern string, h http.Handler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	mux.Handle(pattern, h)
	return nil
}
