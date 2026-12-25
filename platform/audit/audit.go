// Package audit writes the standardised audit trail. Detail fields pass
// through a strict allow-list and redaction layer before being persisted.
package audit

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"

	"github.com/hezhengyue/go-web-base/internal/store"
	"github.com/hezhengyue/go-web-base/platform/ctxutil"
	"github.com/hezhengyue/go-web-base/platform/security"
)

// 审计事件类型与结果使用统一常量。数据库的 CHECK 约束仍在，但错误应该在
// 拼 SQL 之前就暴露：业务模块写错 "data" 时不能等到写库才报 constraint failed。
const (
	EventAuthentication = "authentication"
	EventAuthorization  = "authorization"
	EventDataChange     = "data_change"
	EventSecurity       = "security"
	EventSystem         = "system"

	OutcomeSuccess = "success"
	OutcomeFailure = "failure"

	// 导出分两段写审计：发起（export）在响应开始前落库，服务端写出结果
	// （export_result）在 Flush 之后尽力落库。两者不能混成一条"已完成"。
	ActionExport       = "export"
	ActionExportResult = "export_result"
	ExportPhaseStarted = "started"
	ExportPhaseWritten = "written"
	ExportPhaseFailed  = "write_failed"
)

// ValidEventType 报告 v 是否是审计表允许的事件类型。
func ValidEventType(v string) bool {
	switch v {
	case EventAuthentication, EventAuthorization, EventDataChange, EventSecurity, EventSystem:
		return true
	default:
		return false
	}
}

// ValidOutcome 报告 v 是否是审计表允许的结果。
func ValidOutcome(v string) bool {
	return v == OutcomeSuccess || v == OutcomeFailure
}

// Validate 在写库前校验受约束的枚举字段。它不改写非法值：调用方必须看到
// 明确错误并修正，而不是让 Record 静默落一条被改过类型的记录。
func (ev Event) Validate() error {
	if !ValidEventType(ev.EventType) {
		return fmt.Errorf("审计事件类型不合法: %q（允许 authentication/authorization/data_change/security/system）", ev.EventType)
	}
	if !ValidOutcome(ev.Outcome) {
		return fmt.Errorf("审计结果不合法: %q（允许 success/failure）", ev.Outcome)
	}
	return nil
}

// Event is the canonical five-dimensional audit record.
type Event struct {
	EventType  string // authentication | authorization | data_change | security | system
	Module     string // auth | users | roles | settings
	Action     string // login | logout | create | update | enable | disable | reset_password
	Outcome    string // success | failure
	ActorID    int64
	ActorName  string
	TargetType string
	TargetID   string
	// TargetName 是目标的可读名称（用户名、角色名）。写进 detail 一起落库，
	// 这样目标以后被删掉，审计页仍能显示当时是谁，不会只剩一个 ID。
	TargetName string
	IP         string
	UserAgent  string
	RequestID  string
	Detail     map[string]any
}

// Recorder writes audit rows through Base's internal store. The public
// constructors accept *sql.DB / *sql.Tx so callers never need to touch
// internal/store; transactions can share the caller's transaction.
type Recorder struct {
	q   store.Querier
	log *slog.Logger
}

// New builds a recorder bound to a database handle. Passing a nil logger uses slog.Default().
func New(db *sql.DB, log *slog.Logger) *Recorder {
	if log == nil {
		log = slog.Default()
	}
	return &Recorder{q: store.New(db), log: log}
}

// NewTx builds a recorder that writes inside the caller's transaction.
func NewTx(tx *sql.Tx, log *slog.Logger) *Recorder {
	if log == nil {
		log = slog.Default()
	}
	return &Recorder{q: store.New(tx), log: log}
}

// WithTx returns a recorder bound to a transaction. It shares the logger.
func (r *Recorder) WithTx(tx *sql.Tx) *Recorder {
	if r == nil {
		return nil
	}
	return NewTx(tx, r.log)
}

// 每条审计字段都来自请求或调用方，长度必须收口，否则一次超长 User-Agent
// 或超长 TargetID 就能把库撑大、把内存吃满。数值按“够用即止”取。
const (
	maxCodeRunes      = 32  // event_type / module / action / outcome / target_type
	maxActorRunes     = 128 // actor_name
	maxTargetIDRunes  = 128 // target_id
	maxUserAgentRunes = 256 // user_agent
	maxIPRunes        = 64  // ip
	maxRequestIDRunes = 64  // request_id
)

// Record writes one audit event. Errors are returned so transactional
// callers can roll back; non-transactional callers should log and continue.
func (r *Recorder) Record(ctx context.Context, ev Event) error {
	if err := ev.Validate(); err != nil {
		r.log.Error("reject invalid audit event", "error", err, "event_type", ev.EventType, "outcome", ev.Outcome, "action", ev.Action)
		return err
	}
	actor := sql.NullInt64{}
	if ev.ActorID > 0 {
		actor = sql.NullInt64{Int64: ev.ActorID, Valid: true}
	}
	if ev.RequestID == "" {
		ev.RequestID = ctxutil.RequestID(ctx)
	}
	if ev.IP == "" {
		ev.IP = ctxutil.ClientIP(ctx)
	}
	detail := ev.Detail
	if ev.TargetName != "" {
		// 复制一份再写，避免改动调用方传入的 map。
		detail = make(map[string]any, len(ev.Detail)+1)
		for k, v := range ev.Detail {
			detail[k] = v
		}
		if _, ok := detail["target_name"]; !ok {
			detail["target_name"] = ev.TargetName
		}
	}
	params := store.CreateAuditLogParams{
		EventType:  security.TruncateRunes(ev.EventType, maxCodeRunes),
		Module:     security.TruncateRunes(ev.Module, maxCodeRunes),
		Action:     security.TruncateRunes(ev.Action, maxCodeRunes),
		Outcome:    security.TruncateRunes(ev.Outcome, maxCodeRunes),
		ActorID:    actor,
		ActorName:  security.TruncateRunes(ev.ActorName, maxActorRunes),
		TargetType: security.TruncateRunes(ev.TargetType, maxCodeRunes),
		TargetID:   security.TruncateRunes(ev.TargetID, maxTargetIDRunes),
		Ip:         security.TruncateRunes(ev.IP, maxIPRunes),
		UserAgent:  security.TruncateRunes(ev.UserAgent, maxUserAgentRunes),
		RequestID:  security.TruncateRunes(ev.RequestID, maxRequestIDRunes),
		Detail:     security.BuildDetail(detail),
		CreatedAt:  time.Now().Unix(),
	}
	if err := r.q.CreateAuditLog(ctx, params); err != nil {
		r.log.Error("write audit log", "error", err, "action", ev.Action)
		return err
	}
	return nil
}
