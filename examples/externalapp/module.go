package main

import (
	"context"
	"embed"
	"fmt"
	"html"
	"io"
	"net/http"
	"time"

	"github.com/a-h/templ"

	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/baseapp"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/applayout"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Modules returns the business modules of this external consumer. It imports
// no Base internal package: permissions, menu, route, migration, settings and
// audit detail keys are all registered through the public baseapp API.
func Modules() []baseapp.Module {
	return []baseapp.Module{{
		Name:        "externalapp",
		Permissions: []rbac.Module{rbac.ReadWriteModule("devices", "设备管理")},
		Menus: []baseapp.Menu{{
			Label: "设备管理", Href: "/admin/devices", Permission: "devices:read", Group: "admin",
		}},
		Routes: []baseapp.Route{
			{Pattern: "GET /admin/devices", Guard: baseapp.GuardPermission, Permission: "devices:read", Handler: http.HandlerFunc(devicesPage)},
			{Pattern: "POST /admin/devices/sync", Guard: baseapp.GuardPermission, Permission: "devices:write", Handler: http.HandlerFunc(devicesSync)},
		},
		Migrations: []database.Migration{{Name: "externalapp", FS: migrationFS, Dir: "migrations"}},
		Settings: []settings.Definition{{
			Key: "externalapp.device_sync_timeout", Label: "设备同步超时（秒）",
			Help: "外部示例模块注册到 Base 设置系统的业务设置项。", Kind: settings.KindInt,
			Min: 1, Max: 300, Default: "30", Group: "业务设置",
		}},
		AuditDetailKeys: []string{"device_id", "job_name"},
	}}
}

func devicesPage(w http.ResponseWriter, r *http.Request) {
	rt := baseapp.FromContext(r.Context())
	if rt == nil {
		http.Error(w, "runtime missing", http.StatusInternalServerError)
		return
	}
	var count int
	if err := rt.DB().QueryRowContext(r.Context(), `SELECT COUNT(*) FROM external_devices`).Scan(&count); err != nil {
		http.Error(w, "query devices failed", http.StatusInternalServerError)
		return
	}
	s := ctxutil.Session(r.Context())
	body := templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := fmt.Fprintf(w, `<section><h1>设备管理</h1><p>当前设备数：%d</p>
<p>业务设置 externalapp.device_sync_timeout = %s 秒</p>
<form method="post" action="/admin/devices/sync"><input type="hidden" name="_csrf" value="%s">
<button class="ui-btn ui-btn--primary" type="submit">同步设备</button></form></section>`,
			count, html.EscapeString(rt.Settings().Get("externalapp.device_sync_timeout")), html.EscapeString(s.CSRF))
		return err
	})
	page := applayout.Page("设备管理", "/admin/devices", s, body)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Render(r.Context(), w)
}

func devicesSync(w http.ResponseWriter, r *http.Request) {
	rt := baseapp.FromContext(r.Context())
	if rt == nil {
		http.Error(w, "runtime missing", http.StatusInternalServerError)
		return
	}
	s := ctxutil.Session(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	task, _, err := rt.Tasks().Submit(r.Context(), taskcenter.StartRequest{
		Module: "externalapp", Type: "device_sync", Title: "同步外部设备",
		OwnerID: s.UserID, OwnerName: s.Username, Total: 1,
	}, func(ctx context.Context, h *taskcenter.Handle) error {
		if err := h.Stage("sync", "开始同步设备"); err != nil {
			return err
		}
		now := time.Now().Unix()
		if _, err := rt.DB().ExecContext(ctx,
			`INSERT INTO external_devices (name, created_at) VALUES (?, ?)`,
			fmt.Sprintf("device-%d", now), now); err != nil {
			return err
		}
		return h.Progress(1)
	})
	if err != nil {
		http.Error(w, "submit task failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	_ = rt.Audit().Record(r.Context(), audit.Event{
		EventType: audit.EventDataChange, Module: "externalapp", Action: "sync", Outcome: audit.OutcomeSuccess,
		ActorID: s.UserID, ActorName: s.Username, TargetType: "task", TargetID: task.ID,
		IP: ctxutil.ClientIP(r.Context()), UserAgent: r.UserAgent(), RequestID: ctxutil.RequestID(r.Context()),
		Detail: map[string]any{"device_id": "demo-1", "job_name": task.Title},
	})
	http.Redirect(w, r, "/admin/tasks", http.StatusSeeOther)
}
