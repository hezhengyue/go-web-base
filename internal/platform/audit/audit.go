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
	params := store.CreateAuditLogParams{
		EventType:  ev.EventType,
		Module:     ev.Module,
		Action:     ev.Action,
		Outcome:    ev.Outcome,
		ActorID:    actor,
		ActorName:  ev.ActorName,
		TargetType: ev.TargetType,
		TargetID:   ev.TargetID,
		Ip:         ev.IP,
		UserAgent:  ev.UserAgent,
		RequestID:  ev.RequestID,
		Detail:     security.BuildDetail(ev.Detail),
		CreatedAt:  time.Now().Unix(),
	}
	if err := r.q.CreateAuditLog(ctx, params); err != nil {
		r.log.Error("write audit log", "error", err, "action", ev.Action)
		return err
	}
	return nil
}
