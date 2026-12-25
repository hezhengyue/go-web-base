// Command preview serves the public webui component gallery. It imports only
// webui packages and the standard library, proving the public UI is independent
// from go-web-base/internal business packages.
package main

import (
	"encoding/csv"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

	"github.com/hezhengyue/go-web-base/webui/assets"
	"github.com/hezhengyue/go-web-base/webui/components"
	"github.com/hezhengyue/go-web-base/webui/layouts"
	"github.com/hezhengyue/go-web-base/webui/static"
)

type PreviewRow struct {
	ID          string
	Name        string
	Type        string
	Address     string
	Status      string
	StatusLabel string
	UpdatedAt   string
	Note        string
	Disabled    bool
}

type PreviewData struct {
	Rows       []PreviewRow
	CanWrite   bool
	Query      string
	PageSize   int
	Total      int
	TotalPages int
	Page       int
	Task       components.TaskSnapshot
}

var previewRows = []PreviewRow{
	{ID: "1", Name: "核心交换机", Type: "交换机", Address: "10.0.10.1", Status: "active", StatusLabel: "启用中", UpdatedAt: "2026-12-23 09:30", Note: "机房 A"},
	{ID: "2", Name: "出口路由器", Type: "路由器", Address: "10.0.10.254", Status: "active", StatusLabel: "启用中", UpdatedAt: "2026-12-22 18:10", Note: "主出口"},
	{ID: "3", Name: "备份存储", Type: "存储", Address: "10.0.20.30", Status: "disabled", StatusLabel: "已停用", UpdatedAt: "2026-12-20 11:02", Note: "待下线", Disabled: true},
}

func newPreviewMux() *http.ServeMux {
	mux := http.NewServeMux()
	// 公共静态资源只从 webui/static 提供；Preview 不挂载任何业务静态目录。
	mux.Handle("GET /webui/static/", static.Handler())
	mux.HandleFunc("GET /preview/task-state", previewTaskState)
	mux.HandleFunc("POST /preview/batch", previewRedirect)
	mux.HandleFunc("POST /preview/action", previewRedirect)
	mux.HandleFunc("POST /preview/import", previewRedirect)
	mux.HandleFunc("GET /preview/export", previewExport)
	mux.HandleFunc("GET /", previewPage)
	return mux
}

func main() {
	addr := strings.TrimSpace(os.Getenv("PREVIEW_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:8099"
	}
	log.Printf("webui preview listening on http://%s", addr)
	log.Fatal(http.ListenAndServe(addr, newPreviewMux()))
}

func previewPage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	pageSize := 10
	switch q.Get("page_size") {
	case "20":
		pageSize = 20
	case "50":
		pageSize = 50
	case "100":
		pageSize = 100
	}
	const previewTotal = 25
	totalPages := (previewTotal + pageSize - 1) / pageSize
	data := PreviewData{
		Rows:       previewRows,
		CanWrite:   q.Get("readonly") != "1",
		Query:      q.Get("q"),
		PageSize:   pageSize,
		Total:      previewTotal,
		TotalPages: totalPages,
		Page:       components.ParsePage(q.Get("page"), totalPages),
		Task: components.Normalize(components.TaskSnapshot{
			Status: "running",
			Total:  5,
			Done:   1,
			Stats: []components.TaskStat{
				{Key: "processed", Label: "已处理", Value: 1},
				{Key: "failed", Label: "失败", Value: 0},
			},
			Errors: []components.TaskError{},
		}),
	}
	var flash *components.ToastProps
	switch q.Get("toast") {
	case "error":
		flash = &components.ToastProps{Tone: "error", Message: "预览错误提示", Duration: 3000}
	case "warning":
		flash = &components.ToastProps{Tone: "warn", Message: "预览警告提示", Duration: 3000}
	case "1", "success":
		flash = &components.ToastProps{Tone: "success", Message: "预览操作已提交", Duration: 3000}
	}
	nav := []layouts.NavGroup{{Items: []layouts.NavItem{
		{Label: "组件总览", Href: "/"},
		{Label: "表单", Href: "/#forms"},
		{Label: "任务进度", Href: "/#task"},
	}}}
	if q.Get("nonav") == "1" {
		// 模拟“已登录但没有可见导航项”的布局，用于验证 Shell 无导航分支。
		nav = nil
	}
	page := layouts.Shell(layouts.ShellProps{
		Title:        "公共组件预览",
		CurrentPath:  "/",
		Site:         layouts.Site{Name: "go-web-base webui", HomeURL: "/"},
		User:         &layouts.User{DisplayName: "预览用户", AccountHref: "/", LogoutHref: "/"},
		Nav:          nav,
		Flash:        flash,
		CSRFName:     "_csrf",
		CSRFValue:    "preview-csrf",
		ExtraStyles:  []assets.Style{},
		ExtraScripts: []assets.Script{},
		Body:         PreviewPage(data),
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Render(r.Context(), w); err != nil {
		http.Error(w, "preview render failed", http.StatusInternalServerError)
	}
}

func previewRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/?toast=1", http.StatusSeeOther)
}

func previewExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="webui-preview.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "name", "type", "address", "status"})
	for _, row := range previewRows {
		_ = cw.Write([]string{row.ID, row.Name, row.Type, row.Address, row.Status})
	}
	cw.Flush()
}

var previewTaskStep atomic.Int32

func previewTaskState(w http.ResponseWriter, r *http.Request) {
	step := int(previewTaskStep.Add(1))
	snap := components.TaskSnapshot{
		Status: "running",
		Total:  5,
		Done:   min(1+step, 4),
		Stats: []components.TaskStat{
			{Key: "processed", Label: "已处理", Value: min(1+step, 4)},
			{Key: "failed", Label: "失败", Value: 0},
		},
		Errors: []components.TaskError{},
	}
	if step >= 4 {
		snap.Status = "succeeded"
		snap.Done = 5
		snap.ErrorTotal = 1
		snap.Stats = []components.TaskStat{
			{Key: "processed", Label: "已处理", Value: 4},
			{Key: "failed", Label: "失败", Value: 1},
		}
		snap.Errors = []components.TaskError{{Line: 3, Message: "地址格式不合法"}}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(components.Normalize(snap))
}
