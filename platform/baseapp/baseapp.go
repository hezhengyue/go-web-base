// Package baseapp is the single public initialization entry point for products
// built on go-web-base.
//
// A business project only supplies its own AppID/DisplayName and modules
// (permissions, menus, routes, settings, migrations). Base automatically
// assembles login, session, RBAC, users, roles, audit, settings, system backup,
// task center and the shared UI shell, and mounts business routes through the
// same authentication/permission/security middleware chain as Base core pages.
package baseapp

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/hezhengyue/go-web-base/internal/app"
	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/config"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/security"
	"github.com/hezhengyue/go-web-base/platform/service"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/appnav"
)

// Guard selects the access level enforced by Base for a business route.
type Guard string

const (
	GuardPublic     Guard = "public"
	GuardAuth       Guard = "auth"
	GuardPermission Guard = "permission"
	GuardAdmin      Guard = "admin"
)

// Menu describes a business sidebar entry. Base renders it inside the shared
// shell and filters it by the session's effective RBAC permissions.
type Menu struct {
	Label      string
	Href       string
	Permission string
	AdminOnly  bool
	Group      string // appnav.GroupMain (default) or appnav.GroupAdmin
	IconPath   string
}

// Route describes one business HTTP pattern. Pattern uses Go 1.22 ServeMux
// syntax, e.g. "GET /admin/devices" or "POST /admin/devices/{id}/sync".
// GuardPermission requires Permission to be registered in rbac; Handler is
// wrapped by Base's unified security/permission middleware chain.
type Route struct {
	Pattern    string
	Guard      Guard
	Permission string
	Handler    http.Handler
}

// Module is one business feature module registered at startup.
type Module struct {
	// Name is a stable module identifier (for example "inventory" or "billing").
	Name string
	// Permissions declares this module's RBAC entries. Use
	// rbac.ReadWriteModule("devices", "设备管理") for the standard read/write pair.
	Permissions []rbac.Module
	// Menus are sidebar entries shown by Base's shared layout.
	Menus []Menu
	// Routes are mounted through Base's unified auth/permission/CSRF chain.
	Routes []Route
	// Migrations are business-only goose migration sets. Each module gets its
	// own version table and must not alter Base core tables.
	Migrations []database.Migration
	// Settings adds typed configuration items to Base's settings system.
	Settings []settings.Definition
	// AuditDetailKeys extends Base's audit detail allow-list for this module.
	AuditDetailKeys []string
}

// Options configures Open.
type Options struct {
	AppID       string
	DisplayName string
	Logger      *slog.Logger
	Modules     []Module
	// DisableBootstrap mirrors Base's service mode: fail instead of creating a
	// first-run admin when the database is not initialized. Leave false for
	// normal/console startup; set true when started by an OS service manager.
	DisableBootstrap bool
}

var appIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,40}$`)

func validateOptions(opts Options) error {
	if !appIDPattern.MatchString(strings.TrimSpace(opts.AppID)) {
		return fmt.Errorf("baseapp: AppID %q 不合法（小写字母开头，仅含小写字母、数字、下划线和连字符）", opts.AppID)
	}
	seenModules := make(map[string]bool, len(opts.Modules))
	for _, m := range opts.Modules {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			return errors.New("baseapp: 业务模块缺少 Name")
		}
		if seenModules[name] {
			return fmt.Errorf("baseapp: 业务模块 %q 重复注册", name)
		}
		seenModules[name] = true
	}
	return nil
}

// ServiceMetadata derives OS service identity from Options. Independent
// products keep distinct service names and Linux accounts.
func ServiceMetadata(opts Options) (service.Metadata, error) {
	if err := validateOptions(opts); err != nil {
		return service.Metadata{}, err
	}
	display := strings.TrimSpace(opts.DisplayName)
	if display == "" {
		display = opts.AppID
	}
	user := strings.ReplaceAll(opts.AppID, "-", "_")
	return service.NormalizeMetadata(service.Metadata{
		Name:        opts.AppID,
		DisplayName: display,
		Description: display + " web application built on go-web-base",
		LinuxUser:   user,
	})
}

// Runtime is a started Base platform assembled for one business product.
type Runtime struct {
	inner *app.Runtime
	opts  Options
	core  *app.Core
}

// Open initializes Base and all registered business modules. On any
// configuration error (duplicate permission/menu setting/route, invalid
// migration) startup fails before an HTTP listener is opened, and process-wide
// registration state is rolled back.
func Open(cfg config.Config, opts Options) (*Runtime, error) {
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	display := strings.TrimSpace(opts.DisplayName)
	if display == "" {
		display = opts.AppID
	}
	opts.DisplayName = display
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}

	var extraPerms []rbac.Module
	var navItems []appnav.NavItem
	var routes []app.RouteSpec
	var migrations []database.Migration
	var extraSettings []settings.Definition
	var detailKeys []string

	for _, m := range opts.Modules {
		extraPerms = append(extraPerms, m.Permissions...)
		for _, menu := range m.Menus {
			navItems = append(navItems, appnav.NavItem{
				Label: menu.Label, Href: menu.Href, Permission: menu.Permission,
				AdminOnly: menu.AdminOnly, Group: menu.Group, IconPath: menu.IconPath,
			})
		}
		for _, r := range m.Routes {
			guard, err := mapGuard(r.Guard)
			if err != nil {
				return nil, fmt.Errorf("baseapp: 模块 %s 路由 %s: %w", m.Name, r.Pattern, err)
			}
			routes = append(routes, app.RouteSpec{
				Pattern: r.Pattern, Guard: guard, Permission: r.Permission, Handler: r.Handler,
			})
		}
		migrations = append(migrations, m.Migrations...)
		extraSettings = append(extraSettings, m.Settings...)
		detailKeys = append(detailKeys, m.AuditDetailKeys...)
	}

	// Registration is validated and published before app.Open so seed data,
	// settings defaults and route validation all observe the complete catalog.
	if err := rbac.Configure(extraPerms...); err != nil {
		resetRegistries()
		return nil, fmt.Errorf("baseapp: 注册业务权限失败: %w", err)
	}
	if err := settings.Configure(extraSettings...); err != nil {
		resetRegistries()
		return nil, fmt.Errorf("baseapp: 注册业务设置失败: %w", err)
	}
	if err := appnav.Configure(navItems...); err != nil {
		resetRegistries()
		return nil, fmt.Errorf("baseapp: 注册业务菜单失败: %w", err)
	}
	if err := security.ConfigureDetailKeys(detailKeys...); err != nil {
		resetRegistries()
		return nil, fmt.Errorf("baseapp: 注册审计 detail 字段失败: %w", err)
	}

	core := &app.Core{}
	var runtimeRef *Runtime
	inner, err := app.OpenWithOptions(cfg, log, !opts.DisableBootstrap, app.Options{
		DisplayName: display,
		Migrations:  migrations,
		Routes:      routes,
		Core:        core,
		WrapHandler: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if runtimeRef != nil {
					r = r.WithContext(context.WithValue(r.Context(), runtimeKey{}, runtimeRef))
				}
				next.ServeHTTP(w, r)
			})
		},
	})
	if err != nil {
		resetRegistries()
		return nil, err
	}
	rt := &Runtime{inner: inner, opts: opts, core: core}
	runtimeRef = rt
	return rt, nil
}

type runtimeKey struct{}

// FromContext returns the Runtime serving the current request. Business route
// handlers mounted through baseapp can use it to submit tasks, record audit
// events, read settings or query the shared database without global variables.
func FromContext(ctx context.Context) *Runtime {
	rt, _ := ctx.Value(runtimeKey{}).(*Runtime)
	return rt
}

func mapGuard(g Guard) (app.RouteGuard, error) {
	switch g {
	case "", GuardAuth:
		return app.GuardAuth, nil
	case GuardPublic:
		return app.GuardPublic, nil
	case GuardPermission:
		return app.GuardPermission, nil
	case GuardAdmin:
		return app.GuardAdmin, nil
	default:
		return 0, fmt.Errorf("未知 Guard %q（可用 public/auth/permission/admin）", g)
	}
}

func resetRegistries() {
	rbac.ResetCatalog()
	settings.ResetCatalog()
	appnav.Reset()
	security.ResetDetailKeys()
}

// Run serves HTTP/TLS until ctx is cancelled, then shuts down gracefully.
func (r *Runtime) Run(ctx context.Context) error {
	return r.inner.Run(ctx)
}

// WaitReady waits until the TCP listener is bound.
func (r *Runtime) WaitReady(ctx context.Context) error {
	return r.inner.WaitReady(ctx)
}

// Close stops background workers and releases the database.
func (r *Runtime) Close() error {
	if r == nil || r.inner == nil {
		return nil
	}
	err := r.inner.Close()
	resetRegistries()
	return err
}

// Handler returns the full HTTP handler (Base core pages + business routes).
func (r *Runtime) Handler() http.Handler { return r.inner.Handler() }

// DB returns the shared SQLite handle. Business modules must reuse this handle
// instead of opening a second connection pool.
func (r *Runtime) DB() *sql.DB { return r.inner.DB() }

// Tasks returns Base's task center. Business tasks submitted here appear in
// /admin/tasks with progress, events and cancellation handled by Base.
func (r *Runtime) Tasks() *taskcenter.Manager { return r.inner.Tasks() }

// Audit returns Base's audit recorder. Business audit events are written to
// audit_logs and appear in /admin/audit.
func (r *Runtime) Audit() *audit.Recorder { return r.inner.Audit() }

// Settings returns Base's live settings cache (including registered business
// settings). Read values with Get; updates go through Base's settings page or
// the settings service API.
func (r *Runtime) Settings() *settings.Store { return r.inner.Settings() }

// Bootstrapped reports whether this Open created the first administrator.
func (r *Runtime) Bootstrapped() bool { return r.inner.Bootstrapped() }

// InitialAdminPassword returns the one-time password generated during first
// bootstrapping. It is empty when an existing database was opened. The caller
// should display it once at the console and never persist it.
func (r *Runtime) InitialAdminPassword() string { return r.inner.InitialAdminPassword() }

// Config returns the derived runtime config used by this app.
func (r *Runtime) Config() config.Config { return r.inner.Config() }

// Options returns a copy of the options used to open this runtime.
func (r *Runtime) Options() Options { return r.opts }
