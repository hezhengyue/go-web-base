package main

import (
	"context"
	"embed"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hezhengyue/go-web-base/platform/audit"
	"github.com/hezhengyue/go-web-base/platform/baseapp"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/database"
	"github.com/hezhengyue/go-web-base/platform/rbac"
	"github.com/hezhengyue/go-web-base/platform/settings"
	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/platform/web/applayout"
	"github.com/hezhengyue/go-web-base/webui/components"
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
			{Pattern: "GET /admin/devices/sync", Guard: baseapp.GuardPermission, Permission: "devices:write", Handler: http.HandlerFunc(devicesSyncPage)},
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
	rows, err := rt.DB().QueryContext(r.Context(), `SELECT id, name, created_at FROM external_devices ORDER BY id DESC LIMIT 20`)
	if err != nil {
		http.Error(w, "query devices failed", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	devices := make([]ExternalDeviceRow, 0, 20)
	for rows.Next() {
		var row ExternalDeviceRow
		var createdAt int64
		if err := rows.Scan(&row.ID, &row.Name, &createdAt); err != nil {
			http.Error(w, "scan devices failed", http.StatusInternalServerError)
			return
		}
		row.CreatedAt = time.Unix(createdAt, 0).Format("2006-01-02 15:04:05")
		devices = append(devices, row)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "read devices failed", http.StatusInternalServerError)
		return
	}
	q := r.URL.Query()
	s := ctxutil.Session(r.Context())
	body := DevicesListPage(DevicesListData{
		Devices:     devices,
		Query:       q.Get("q"),
		PageSize:    20,
		Total:       len(devices),
		TotalPages:  1,
		Page:        components.ParsePage("1", 1),
		SyncTimeout: rt.Settings().Get("externalapp.device_sync_timeout"),
	})
	page := applayout.Page("设备管理", "/admin/devices", s, body)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = page.Render(r.Context(), w)
}

func devicesSyncPage(w http.ResponseWriter, r *http.Request) {
	rt := baseapp.FromContext(r.Context())
	if rt == nil {
		http.Error(w, "runtime missing", http.StatusInternalServerError)
		return
	}
	s := ctxutil.Session(r.Context())
	body := DevicesSyncPage(DevicesSyncData{
		CSRF:    s.CSRF,
		Timeout: rt.Settings().Get("externalapp.device_sync_timeout"),
	})
	page := applayout.Page("同步设备", "/admin/devices", s, body)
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
	deviceName := strings.TrimSpace(r.PostFormValue("name"))
	task, _, err := rt.Tasks().Submit(r.Context(), taskcenter.StartRequest{
		Module: "externalapp", Type: "device_sync", Title: "同步外部设备",
		OwnerID: s.UserID, OwnerName: s.Username, Total: 1,
	}, func(ctx context.Context, h *taskcenter.Handle) error {
		if err := h.Stage("sync", "开始同步设备"); err != nil {
			return err
		}
		now := time.Now().Unix()
		name := deviceName
		if name == "" {
			name = fmt.Sprintf("device-%d", now)
		}
		if _, err := rt.DB().ExecContext(ctx,
			`INSERT INTO external_devices (name, created_at) VALUES (?, ?)`,
			name, now); err != nil {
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
