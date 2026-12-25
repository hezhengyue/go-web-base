// Package jobs 是后台任务的内存注册表：谁发起了什么任务、跑到第几条、
// 各项统计、哪些行出错。它不执行任务，也不认识业务字段——导入循环仍然写在
// 业务模块里，这里只记录执行状态。
//
// 边界：任务不落盘，进程重启即丢失，因此不承诺断点续跑；需要历史查询和
// 重试时再考虑 SQLite 任务表，而不是现在加。
package jobs

import (
	"errors"
	"time"
)

// Status 是任务的执行状态。第一版只有三个，不做状态机。
type Status string

const (
	// StatusRunning 表示任务正在执行。
	StatusRunning Status = "running"
	// StatusSucceeded 表示任务正常结束，不代表每条数据都成功，
	// 逐条结果看 Stats 与 Errors。
	StatusSucceeded Status = "succeeded"
	// StatusFailed 表示任务因整体性错误中止（例如数据库不可用），
	// 不是"某些行校验没过"。
	StatusFailed Status = "failed"
)

// Stat 是一项动态统计。Key 供程序使用，Label 直接展示给用户，
// 组件不认识 Created/Updated/Skipped 这类业务含义，只按顺序渲染。
type Stat struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Value int    `json:"value"`
}

// Entry 是一条按行记录的错误。Line 为 0 表示与具体行无关（例如文件打不开）。
type Entry struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Snapshot 是任务的只读快照，可以安全地交给 HTTP 处理器序列化，
// 与内部对象完全隔离。
type Snapshot struct {
	ID         string    `json:"id"`
	Module     string    `json:"module"`
	Status     Status    `json:"status"`
	Total      int       `json:"total"`
	Done       int       `json:"done"`
	Stats      []Stat    `json:"stats"`
	Errors     []Entry   `json:"errors"`
	ErrorTotal int       `json:"error_total"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Percent 返回 0–100 的整数进度，供进度条直接使用。
//
// 用 float64 计算而不是 Done*100/Total：Done*100 在 32 位平台（int 为
// 32 位）或 Done 接近 MaxInt 时会溢出成负数，进度条直接反向跳。百分比
// 只需要整数结果，float64 的精度完全够用。
func (s Snapshot) Percent() int {
	if s.Total <= 0 {
		if s.Status == StatusSucceeded {
			return 100
		}
		return 0
	}
	// 先在 float 里夹紧再转 int：Done 远大于 Total 时 ratio*100 可能超出
	// int 范围，直接 int(...) 在部分平台会得到负数。
	ratio := float64(s.Done) / float64(s.Total)
	if ratio >= 1 {
		return 100
	}
	if ratio <= 0 {
		return 0
	}
	return int(ratio * 100)
}

var (
	// ErrNotFound 同时覆盖"任务不存在""已过期""不属于当前用户"三种情况：
	// 调用方不需要区分，也不应该让外部借此判断某个 ID 是否存在。
	ErrNotFound = errors.New("任务不存在或已失效")
	// ErrTooManyRunning 表示同时运行的任务数达到上限。
	ErrTooManyRunning = errors.New("同时运行的任务过多，请稍后再试")
	// ErrFinished 表示任务已经结束，不能再更新。
	ErrFinished = errors.New("任务已结束")
)
