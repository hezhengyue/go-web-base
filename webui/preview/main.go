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

type StandardFormField struct {
	Label    string
	Name     string
	ID       string
	Required bool
	Optional bool
	Full     bool
	Hint     string
	Kind     string
	Value    string
	Options  []StandardFormOption
}

type StandardFormOption struct {
	Value string
	Label string
}

type StandardFormSection struct {
	Index       string
	Title       string
	Description string
	Fields      []StandardFormField
}

type StandardFormData struct {
	Variant         string
	Title           string
	CardTitle       string
	CardDescription string
	Sections        []StandardFormSection
	Submitted       bool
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
	mux.HandleFunc("GET /standards/list", previewStandardListPage)
	mux.HandleFunc("GET /standards/detail", previewStandardDetailPage)
	mux.HandleFunc("GET /standards/dialog", previewStandardDialogPage)
	mux.HandleFunc("POST /standards/dialog", previewStandardDialogSubmit)
	mux.HandleFunc("GET /standards/form", previewStandardFormPage)
	mux.HandleFunc("POST /standards/form", previewStandardFormSubmit)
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
	nav := previewNav()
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

func previewNav() []layouts.NavGroup {
	return []layouts.NavGroup{{Items: []layouts.NavItem{
		{Label: "组件总览", Href: "/"},
		{Label: "标准列表", Href: "/standards/list"},
		{Label: "标准详情", Href: "/standards/detail"},
		{Label: "标准表单", Href: "/standards/form"},
		{Label: "标准弹窗", Href: "/standards/dialog"},
		{Label: "表单", Href: "/#forms"},
		{Label: "任务进度", Href: "/#task"},
	}}}
}

func previewPageSize(raw string) int {
	switch raw {
	case "20":
		return 20
	case "50":
		return 50
	case "100":
		return 100
	default:
		return 10
	}
}

func standardFormVariant(raw string) string {
	if strings.TrimSpace(raw) == "long" {
		return "long"
	}
	return "short"
}

func standardVariantButtonClass(current, target string) string {
	if current == target {
		return "ui-btn--primary"
	}
	return "ui-btn--secondary"
}

func standardFormData(variant string, submitted bool) StandardFormData {
	variant = standardFormVariant(variant)
	sections := []StandardFormSection{{
		Index:       "01",
		Title:       "基本信息",
		Description: "FormSection + FormField 组合；保存栏位于本卡片之外。",
		Fields: []StandardFormField{
			{Label: "名称", Name: "name", ID: "standards-name", Required: true, Value: "标准表单示例"},
			{Label: "管理地址", Name: "field_1_2", ID: "standards-field-1-2", Required: true, Value: "10.0.10.1", Hint: "填写内网可访问的地址。"},
			{
				Label: "类型", Name: "field_1_3", ID: "standards-field-1-3", Kind: "select", Value: "switch",
				Options: []StandardFormOption{{Value: "switch", Label: "交换机"}, {Value: "router", Label: "路由器"}, {Value: "storage", Label: "存储"}},
			},
			{Label: "备注", Name: "field_1_4", ID: "standards-field-1-4", Optional: true, Full: true, Value: "短表单用于验证保存栏紧跟卡片且不悬空。"},
		},
	}}
	if variant == "long" {
		sections = append(sections,
			StandardFormSection{
				Index:       "02",
				Title:       "网络配置",
				Description: "长表单滚动时，保存栏应吸附在视口底部且不遮挡最后一个字段。",
				Fields: []StandardFormField{
					{Label: "网关", Name: "field_2_1", ID: "standards-field-2-1", Value: "10.0.10.254"},
					{Label: "DNS", Name: "field_2_2", ID: "standards-field-2-2", Value: "223.5.5.5"},
					{Label: "VLAN", Name: "field_2_3", ID: "standards-field-2-3", Optional: true, Value: "100"},
					{Label: "端口", Name: "field_2_4", ID: "standards-field-2-4", Optional: true, Value: "443", Hint: "管理端口。"},
				},
			},
			StandardFormSection{
				Index:       "03",
				Title:       "认证信息",
				Description: "仅用于布局验证，不会提交到真实业务系统。",
				Fields: []StandardFormField{
					{Label: "用户名", Name: "field_3_1", ID: "standards-field-3-1", Value: "preview-user"},
					{Label: "认证域", Name: "field_3_2", ID: "standards-field-3-2", Optional: true, Value: "default"},
					{Label: "超时时间（秒）", Name: "field_3_3", ID: "standards-field-3-3", Value: "30"},
					{Label: "证书备注", Name: "field_3_4", ID: "standards-field-3-4", Optional: true, Value: "自签名证书"},
				},
			},
			StandardFormSection{
				Index:       "04",
				Title:       "备份策略",
				Description: "字段数量和卡片高度用于制造真实的页面滚动场景。",
				Fields: []StandardFormField{
					{Label: "备份周期", Name: "field_4_1", ID: "standards-field-4-1", Value: "每日 02:00"},
					{Label: "保留天数", Name: "field_4_2", ID: "standards-field-4-2", Value: "30"},
					{Label: "存储路径", Name: "field_4_3", ID: "standards-field-4-3", Full: true, Value: "/data/backups/preview"},
					{Label: "策略说明", Name: "field_4_4", ID: "standards-field-4-4", Optional: true, Full: true, Value: "仅用于 FormFooter 滚动与遮挡验证。"},
				},
			},
			StandardFormSection{
				Index:       "05",
				Title:       "通知设置",
				Description: "最后一个字段必须位于保存栏上方，不能被保存栏遮挡。",
				Fields: []StandardFormField{
					{Label: "收件人", Name: "field_5_1", ID: "standards-field-5-1", Value: "ops@example.invalid"},
					{Label: "抄送", Name: "field_5_2", ID: "standards-field-5-2", Optional: true, Value: "admin@example.invalid"},
					{Label: "重试次数", Name: "field_5_3", ID: "standards-field-5-3", Value: "3"},
					{Label: "最后字段", Name: "field_5_4", ID: "standards-last-field", Optional: true, Full: true, Value: "最后一个字段，不应被底部保存栏遮挡。"},
				},
			},
		)
	} else {
		// 短表单只保留一行字段，确保在 1440x900 下内容短于一屏，
		// 用来验证保存栏确实紧跟卡片而不是被 sticky 吸附到视口底部。
		shortFields := []StandardFormField{
			{Label: "名称", Name: "name", ID: "standards-name", Required: true, Value: "标准表单示例"},
			{Label: "管理地址", Name: "field_1_2", ID: "standards-last-field", Required: true, Value: "10.0.10.1"},
		}
		sections[0].Fields = shortFields
	}
	title := "标准表单页（短表单）"
	cardTitle := "短表单（内容短于一屏）"
	cardDescription := "用于验证保存栏在流内紧跟卡片、不悬空，并且左侧说明、右侧按钮。"
	if variant == "long" {
		title = "标准表单页（长表单）"
		cardTitle = "长表单（内容超过一屏）"
		cardDescription = "用于验证页面滚动过程中保存栏吸底、末尾不遮挡最后一个字段，以及不同屏幕宽度下的布局。"
	}
	return StandardFormData{
		Variant:         variant,
		Title:           title,
		CardTitle:       cardTitle,
		CardDescription: cardDescription,
		Sections:        sections,
		Submitted:       submitted,
	}
}

func previewStandardListPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	pageSize := previewPageSize(q.Get("page_size"))
	const total = 25
	totalPages := (total + pageSize - 1) / pageSize
	data := StandardListData{
		Query:      q.Get("q"),
		PageSize:   pageSize,
		Total:      total,
		TotalPages: totalPages,
		Page:       components.ParsePage(q.Get("page"), totalPages),
	}
	page := layouts.Shell(layouts.ShellProps{
		Title:        "标准列表页",
		CurrentPath:  "/standards/list",
		Site:         layouts.Site{Name: "go-web-base webui", HomeURL: "/"},
		User:         &layouts.User{DisplayName: "预览用户", AccountHref: "/", LogoutHref: "/"},
		Nav:          previewNav(),
		CSRFName:     "_csrf",
		CSRFValue:    "preview-csrf",
		ExtraStyles:  []assets.Style{},
		ExtraScripts: []assets.Script{},
		Body:         StandardListPage(data),
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Render(r.Context(), w); err != nil {
		http.Error(w, "standard list render failed", http.StatusInternalServerError)
	}
}

func previewStandardDetailPage(w http.ResponseWriter, r *http.Request) {
	page := layouts.Shell(layouts.ShellProps{
		Title:        "标准详情页",
		CurrentPath:  "/standards/detail",
		Site:         layouts.Site{Name: "go-web-base webui", HomeURL: "/"},
		User:         &layouts.User{DisplayName: "预览用户", AccountHref: "/", LogoutHref: "/"},
		Nav:          previewNav(),
		CSRFName:     "_csrf",
		CSRFValue:    "preview-csrf",
		ExtraStyles:  []assets.Style{},
		ExtraScripts: []assets.Script{},
		Body:         StandardDetailPage(),
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Render(r.Context(), w); err != nil {
		http.Error(w, "standard detail render failed", http.StatusInternalServerError)
	}
}

func previewStandardDialogPage(w http.ResponseWriter, r *http.Request) {
	var flash *components.ToastProps
	if r.URL.Query().Get("submitted") == "1" {
		flash = &components.ToastProps{Tone: "success", Message: "标准弹窗已提交：Dialog Actions 通过 form 属性关联表单", Duration: 3000}
	}
	page := layouts.Shell(layouts.ShellProps{
		Title:        "标准弹窗页",
		CurrentPath:  "/standards/dialog",
		Site:         layouts.Site{Name: "go-web-base webui", HomeURL: "/"},
		User:         &layouts.User{DisplayName: "预览用户", AccountHref: "/", LogoutHref: "/"},
		Nav:          previewNav(),
		Flash:        flash,
		CSRFName:     "_csrf",
		CSRFValue:    "preview-csrf",
		ExtraStyles:  []assets.Style{},
		ExtraScripts: []assets.Script{},
		Body:         StandardDialogPage(),
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Render(r.Context(), w); err != nil {
		http.Error(w, "standard dialog render failed", http.StatusInternalServerError)
	}
}

func previewStandardDialogSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if r.PostFormValue("_csrf") != "preview-csrf" {
		http.Error(w, "invalid csrf", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(r.PostFormValue("name")) == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/standards/dialog?submitted=1", http.StatusSeeOther)
}

func previewStandardFormPage(w http.ResponseWriter, r *http.Request) {
	variant := standardFormVariant(r.URL.Query().Get("variant"))
	submitted := r.URL.Query().Get("submitted") == "1"
	var flash *components.ToastProps
	if submitted {
		flash = &components.ToastProps{Tone: "success", Message: "标准表单已提交：外部表单关联与 CSRF 传递正常", Duration: 3000}
	}
	page := layouts.Shell(layouts.ShellProps{
		Title:        "标准表单页",
		CurrentPath:  "/standards/form",
		Site:         layouts.Site{Name: "go-web-base webui", HomeURL: "/"},
		User:         &layouts.User{DisplayName: "预览用户", AccountHref: "/", LogoutHref: "/"},
		Nav:          previewNav(),
		Flash:        flash,
		CSRFName:     "_csrf",
		CSRFValue:    "preview-csrf",
		ExtraStyles:  []assets.Style{},
		ExtraScripts: []assets.Script{},
		Body:         StandardFormPage(standardFormData(variant, submitted)),
	})
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := page.Render(r.Context(), w); err != nil {
		http.Error(w, "standard form render failed", http.StatusInternalServerError)
	}
}

func previewStandardFormSubmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if r.PostFormValue("_csrf") != "preview-csrf" {
		http.Error(w, "invalid csrf", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(r.PostFormValue("name")) == "" {
		http.Error(w, "name required", http.StatusBadRequest)
		return
	}
	variant := standardFormVariant(r.PostFormValue("variant"))
	http.Redirect(w, r, "/standards/form?variant="+variant+"&submitted=1", http.StatusSeeOther)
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
