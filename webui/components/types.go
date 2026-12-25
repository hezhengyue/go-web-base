package components

import "github.com/a-h/templ"

// Tone is the shared semantic tone used by buttons, dialogs and toasts.
type Tone string

const (
	ToneDefault Tone = ""
	TonePrimary Tone = "primary"
	ToneDanger  Tone = "danger"
	ToneSuccess Tone = "success"
	ToneWarning Tone = "warn"
)

// HiddenInput is a generic hidden form field supplied by a business project.
type HiddenInput struct {
	Name  string
	Value string
}

type PageHeaderProps struct {
	Eyebrow     string
	Title       string
	Description string
	Actions     templ.Component
}

type CardProps struct {
	ID      string
	Class   string
	Compact bool
	Body    templ.Component
}

type FilterBarProps struct {
	Action      string
	Left        templ.Component
	Fields      templ.Component
	Actions     templ.Component
	SubmitLabel string
	ResetHref   string
	ResetLabel  string
	ResetTitle  string
}

// PopoverProps is a toolbar button that toggles a bordered panel anchored to
// the right edge of the toolbar. Body renders inside the panel.
type PopoverProps struct {
	ID    string
	Label string
	Title string
	Body  templ.Component
}

// ListSearchProps 是列表工具栏搜索框的参数。占位文字固定为「搜索」，
// 不开放给调用方自定义。
type ListSearchProps struct {
	Target string
	Label  string
}

type ListToolbarProps struct {
	Title     string
	CountText string
	Search    *ListSearchProps
	Actions   templ.Component
}

type DataTableProps struct {
	ID string
	// ColumnCount 是空状态行 colspan 的显式列数契约，调用方必须提供；
	// 不再通过渲染 Head 统计 <th> 数量推导，避免重复渲染和复杂表头解析。
	ColumnCount  int
	Head         templ.Component
	Rows         templ.Component
	Footer       templ.Component
	Empty        bool
	EmptyContent templ.Component
}

type BatchSelectAllProps struct {
	For       string
	Label     string
	ShowLabel bool
}

type RowSelectProps struct {
	For      string
	Name     string
	Value    string
	Label    string
	Disabled bool
}

type BatchAction struct {
	Label    string
	Value    string
	Tone     Tone
	Confirm  string
	IconPath string
}

type BatchSelectProps struct {
	ID          string
	Action      string
	CSRFName    string
	CSRFValue   string
	Hidden      []HiddenInput
	Unit        string
	SubmitLabel string
	Actions     []BatchAction
	Confirm     string
	Tone        Tone
	Hint        string
	// ForbiddenMessage 非空时，若选中行带 data-ui-batch-forbidden 属性，
	// 底部栏直接显示这段错误并禁用提交按钮（例如选中了超级管理员）。
	ForbiddenMessage string
	Fixed            bool
}

type ListFooterProps struct {
	Left  templ.Component
	Right templ.Component
}

type PaginationProps struct {
	Action          string
	Query           map[string][]string
	Page            int
	TotalPages      int
	Total           int
	PageSize        int
	PageSizeOptions []int
	Label           string
}

type PageSizeProps struct {
	Name    string
	Value   int
	Options []int
	Label   string
}

type ExportActionProps struct {
	BasePath string
	Query    map[string][]string
	Label    string
	Disabled bool
	Hint     string
}

type ImportPageProps struct {
	Title       string
	Description string
	Notice      string
	Error       string
	Intro       templ.Component
	Body        templ.Component
	Footer      templ.Component
}

type ImportFormProps struct {
	Action       string
	CSRFName     string
	CSRFValue    string
	FileName     string
	FileLabel    string
	Accept       string
	TemplateHref string
	TemplateText string
	ExtraFields  templ.Component
	SubmitLabel  string
	CancelHref   string
	Disabled     bool
	Hint         string
}

type ImportField struct {
	Name     string
	Required bool
	Note     string
}

type ImportSchemaProps struct {
	Fields []ImportField
}

type FormLayoutProps struct {
	ID        string
	Action    string
	Method    string
	Multipart bool
	CSRFName  string
	CSRFValue string
	HXPost    string
	HXTarget  string
	HXSwap    string
	Errors    string
	Body      templ.Component
	Footer    templ.Component
}

type FormFooterProps struct {
	Form        string
	Title       string
	Hint        string
	SubmitLabel string
	CancelHref  string
	CancelLabel string
	Extra       templ.Component
}

type FormSectionProps struct {
	Index       string
	Title       string
	Description string
	Body        templ.Component
}

type FormFieldProps struct {
	Label    string
	For      string
	Required bool
	Optional bool
	Hint     string
	Full     bool
	Control  templ.Component
}

type DialogProps struct {
	ID          string
	Title       string
	Tone        Tone
	AutoOpen    bool
	Dismissible bool
	Body        templ.Component
	Actions     templ.Component
}

type ToastProps struct {
	Tone     string
	Message  string
	Duration int
}

type EmptyStateProps struct {
	Title       string
	Description string
	Actions     templ.Component
	Compact     bool
}

type LoadingStateProps struct {
	ID     string
	Label  string
	Inline bool
}

type TaskStat struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value int    `json:"value"`
}

type TaskError struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// TaskSnapshot is the single JSON contract consumed by task-progress.js.
// Status is one of running, succeeded or failed. Stats and Errors are always
// non-nil arrays when serialized by a business handler; Normalize enforces the
// same invariant for initial server-side rendering.
type TaskSnapshot struct {
	Status     string      `json:"status"`
	Total      int         `json:"total"`
	Done       int         `json:"done"`
	Stats      []TaskStat  `json:"stats"`
	Errors     []TaskError `json:"errors"`
	ErrorTotal int         `json:"error_total"`

	// 以下字段为任务中心新增的向后兼容扩展；旧调用方只读前六个字段即可。
	ID                string `json:"id,omitempty"`
	Module            string `json:"module,omitempty"`
	Type              string `json:"type,omitempty"`
	Title             string `json:"title,omitempty"`
	OwnerID           int64  `json:"owner_id,omitempty"`
	OwnerName         string `json:"owner_name,omitempty"`
	Message           string `json:"message,omitempty"`
	CancelReason      string `json:"cancel_reason,omitempty"`
	CreatedAt         string `json:"created_at,omitempty"`
	UpdatedAt         string `json:"updated_at,omitempty"`
	StartedAt         string `json:"started_at,omitempty"`
	FinishedAt        string `json:"finished_at,omitempty"`
	CancelRequestedAt string `json:"cancel_requested_at,omitempty"`
}

// Normalize returns a copy with nil slices replaced by empty slices and an
// empty status treated as running. It never invents business data.
func Normalize(s TaskSnapshot) TaskSnapshot {
	if s.Status == "" {
		s.Status = "running"
	}
	if s.Stats == nil {
		s.Stats = []TaskStat{}
	}
	if s.Errors == nil {
		s.Errors = []TaskError{}
	}
	if s.ErrorTotal < len(s.Errors) {
		s.ErrorTotal = len(s.Errors)
	}
	return s
}

type TaskProgressProps struct {
	Title          string
	TaskID         string
	StateURL       string
	Initial        TaskSnapshot
	ReloadOnFinish bool
	Hint           string
	// CancelURL 与 CancelCSRF 同时非空时渲染“取消任务”按钮；任务进入终态或
	// 已请求取消后按钮自动隐藏。没有这两个字段的旧调用方不受影响。
	CancelURL  string
	CancelCSRF string
}
