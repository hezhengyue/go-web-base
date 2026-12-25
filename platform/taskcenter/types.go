// Package taskcenter 是 go-web-base 的通用任务执行中心公共 API。
//
// 它只负责任务状态、进度、阶段事件、取消和历史，持久化任务主记录与事件，
// 但刻意不做自动重试、断点续跑或定时队列。真正的后台执行仍由应用自己的
// worker 生命周期控制；任务中心通过 Runner 接口接入，不引用任何应用内部
// 包、HTTP Handler、模板页面或业务模块。
//
// 存储使用任务中心约定的 SQLite 表结构（task_center_tasks /
// task_center_events），迁移由应用自己的 Goose migration 管理，本包不自动
// 建表。公共 API 只依赖标准库。
package taskcenter

import (
	"errors"
	"time"
)

// Status 是任务状态机的状态值。新增状态只允许追加，不能改变已有值的字符串。
type Status string

const (
	// StatusQueued 表示任务已登记、尚未开始执行。
	StatusQueued Status = "queued"
	// StatusRunning 表示任务正在执行。
	StatusRunning Status = "running"
	// StatusSucceeded 表示任务正常结束；部分行失败仍属于该状态，
	// 逐条明细看 Errors / ErrorTotal / Stats。
	StatusSucceeded Status = "succeeded"
	// StatusFailed 表示任务因整体性错误中止（例如数据库不可用、发送异常）。
	StatusFailed Status = "failed"
	// StatusCancelRequested 表示用户已请求取消，取消信号已传给 worker，
	// 任务正在等待 worker 退出。它不是终态，仍可继续记录进度直到结束。
	StatusCancelRequested Status = "cancel_requested"
	// StatusCancelled 表示任务因用户取消而结束。
	StatusCancelled Status = "cancelled"
	// StatusInterrupted 表示任务因服务停止或进程重启而中断，不会自动续跑。
	StatusInterrupted Status = "interrupted"
)

// Valid 报告状态值是否是任务中心认识的状态。
func (s Status) Valid() bool {
	switch s {
	case StatusQueued, StatusRunning, StatusSucceeded, StatusFailed,
		StatusCancelRequested, StatusCancelled, StatusInterrupted:
		return true
	default:
		return false
	}
}

// Terminal 报告状态是否是终态。终态不可再被进度、统计或状态更新覆盖。
func (s Status) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusCancelled, StatusInterrupted:
		return true
	default:
		return false
	}
}

// Active 报告状态是否仍占用并发名额（尚未进入终态）。
func (s Status) Active() bool {
	return s.Valid() && !s.Terminal()
}

// CanCancel 报告当前状态是否接受用户取消请求。
func (s Status) CanCancel() bool {
	return s == StatusQueued || s == StatusRunning
}

// 限制常量：错误消息、事件消息、事件数量都有上限，避免单个任务把内存或
// 数据库撑满。业务侧不需要也不允许自行放大这些上限。
const (
	// MaxErrorMessageRunes 是单条错误消息保留的最大字符数（含省略号）。
	MaxErrorMessageRunes = 1024
	// MaxEventMessageRunes 是单条事件消息保留的最大字符数（含省略号）。
	MaxEventMessageRunes = 512
	// MaxEventStageRunes 是阶段名保留的最大字符数。
	MaxEventStageRunes = 64
	// MaxEvents 是单个任务保留的阶段事件条数上限，超出后丢弃最旧的事件。
	MaxEvents = 200
	// DefaultMaxRunning 是同时处于非终态的任务数上限。
	DefaultMaxRunning = 8
	// DefaultMaxErrors 是单个任务保留的错误明细条数上限，超出只累计总数。
	DefaultMaxErrors = 100
	// DefaultRetention 是终态任务（及其事件）的默认保留时长。
	DefaultRetention = 30 * 24 * time.Hour
)

// 事件类型常量。类型值写入数据库，展示文案由页面层决定。
const (
	EventCreated         = "created"
	EventStarted         = "started"
	EventStage           = "stage"
	EventCancelRequested = "cancel_requested"
	EventSucceeded       = "succeeded"
	EventFailed          = "failed"
	EventCancelled       = "cancelled"
	EventInterrupted     = "interrupted"
)

var (
	// ErrNotFound 同时覆盖"任务不存在""不属于当前用户"两种情况：
	// 调用方不需要区分，也不应该让外部借此判断某个 ID 是否存在。
	ErrNotFound = errors.New("任务不存在或已失效")
	// ErrTooManyRunning 表示同时处于非终态的任务数达到上限。
	ErrTooManyRunning = errors.New("同时运行的任务过多，请稍后再试")
	// ErrFinished 表示任务已经进入终态，不能再更新或取消。
	ErrFinished = errors.New("任务已结束")
	// ErrNotCancellable 表示当前状态不接受取消请求（例如已在取消中）。
	// 重复取消 cancel_requested 是幂等的，不会返回该错误。
	ErrNotCancellable = errors.New("任务当前状态不可取消")
	// ErrActive 表示任务尚未结束，不能删除。
	ErrActive = errors.New("任务尚未结束，不能删除")
	// ErrStopped 表示 worker 生命周期已停止，任务无法启动。
	ErrStopped = errors.New("服务正在停止，无法启动任务")
	// ErrInvalid 表示调用参数不合法。
	ErrInvalid = errors.New("任务参数不合法")
	// ErrCancelledByUser 是用户取消任务时传给 worker Context 的取消原因。
	ErrCancelledByUser = errors.New("用户取消任务")
)

// Stat 是一项动态统计。Key 供程序使用，Label 直接展示给用户，
// 组件不认识 Created/Updated/Skipped 这类业务含义，只按顺序渲染。
type Stat struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value int    `json:"value"`
}

// Entry 是一条按行记录的错误。Line 为 0 表示与具体行无关。
type Entry struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Snapshot 是任务的只读快照：前六个 JSON 字段与旧 TaskSnapshot 完全一致
// （status / total / done / stats / errors / error_total），其余字段均为
// 向后兼容的新增扩展。Stats 与 Errors 始终是非 nil 切片。
type Snapshot struct {
	ID                string     `json:"id,omitempty"`
	Module            string     `json:"module,omitempty"`
	Type              string     `json:"type,omitempty"`
	Title             string     `json:"title,omitempty"`
	OwnerID           int64      `json:"owner_id,omitempty"`
	OwnerName         string     `json:"owner_name,omitempty"`
	ClientIP          string     `json:"client_ip,omitempty"`
	Status            Status     `json:"status"`
	Total             int        `json:"total"`
	Done              int        `json:"done"`
	Stats             []Stat     `json:"stats"`
	Errors            []Entry    `json:"errors"`
	ErrorTotal        int        `json:"error_total"`
	Message           string     `json:"message,omitempty"`
	CancelReason      string     `json:"cancel_reason,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	StartedAt         *time.Time `json:"started_at,omitempty"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	CancelRequestedAt *time.Time `json:"cancel_requested_at,omitempty"`
}

// Percent 返回 0–100 的整数进度，供进度条直接使用。total<=0 时只有
// succeeded 视为 100%，其余返回 0（调用方应按"总量未知"只显示已处理数）。
func (s Snapshot) Percent() int {
	if s.Total <= 0 {
		if s.Status == StatusSucceeded {
			return 100
		}
		return 0
	}
	ratio := float64(s.Done) / float64(s.Total)
	if ratio >= 1 {
		return 100
	}
	if ratio <= 0 {
		return 0
	}
	return int(ratio * 100)
}

// Event 是任务的一条阶段事件。
type Event struct {
	ID        int64     `json:"id"`
	TaskID    string    `json:"task_id"`
	Type      string    `json:"type"`
	Stage     string    `json:"stage,omitempty"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"created_at"`
}

// StartRequest 描述一次任务提交。Module/Type/Title 由业务方给出，OwnerID
// 是发起人，所有查询与取消都按 OwnerID 校验归属。IdempotencyKey 非空时，
// 同一 Module + OwnerID + Key 在任务保留期内只创建一个任务。
type StartRequest struct {
	Module         string
	Type           string
	Title          string
	OwnerID        int64
	OwnerName      string
	ClientIP       string
	Total          int
	IdempotencyKey string
}

// ListFilter 是任务历史查询条件。OwnerID > 0 时只返回该用户的任务；
// 传 0 表示不按用户过滤（仅供受控的管理/运维代码使用）。
type ListFilter struct {
	OwnerID   int64
	OwnerName string
	Module    string
	Type      string
	Status    Status
	Query     string
	Limit     int
	Offset    int
}

// Options 配置任务中心。零值可用，缺省项按默认常量补齐。
type Options struct {
	// MaxRunning 是同时处于非终态的任务数上限。
	MaxRunning int
	// MaxErrors 是单个任务保留的错误明细条数上限。
	MaxErrors int
	// MaxEvents 是单个任务保留的事件条数上限。
	MaxEvents int
	// Retention 是终态任务的保留时长，过期后由 PurgeExpired 清理。
	Retention time.Duration
	// Now 仅测试使用，留空取 time.Now。
	Now func() time.Time
}
