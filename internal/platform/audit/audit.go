// Package audit writes the standardised audit trail. Detail fields pass
// through a strict allow-list and redaction layer before being persisted.
package audit

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"goweb/internal/platform/ctxutil"
	"goweb/internal/platform/security"
	"goweb/internal/store"
)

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

// Recorder writes audit rows through a store.Querier, which may be a
// transaction so audit writes can share the business transaction.
type Recorder struct {
	q   store.Querier
	log *slog.Logger
}

// New builds a recorder. Passing a nil logger uses slog.Default().
func New(q store.Querier, log *slog.Logger) *Recorder {
	if log == nil {
		log = slog.Default()
	}
	return &Recorder{q: q, log: log}
}

// WithQuerier returns a recorder bound to another querier (typically
// store.New(tx) inside a business transaction).
func (r *Recorder) WithQuerier(q store.Querier) *Recorder {
	return New(q, r.log)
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
