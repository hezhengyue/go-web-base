// Package taskview adapts go-web-base's taskcenter snapshot to the public
// webui TaskSnapshot JSON contract. Keeping this conversion in one internal
// package prevents separate pages from drifting in status or null-array rules.
package taskview

import (
	"time"

	"github.com/hezhengyue/go-web-base/platform/taskcenter"
	"github.com/hezhengyue/go-web-base/webui/components"
)

// ToSnapshot maps taskcenter.Status values to the public protocol. Unknown
// future statuses map to failed rather than leaking an unsupported value to
// task-progress.js. Empty stats/errors become non-nil slices so JSON encodes []
// instead of null. The first six fields stay identical to the legacy contract;
// all other fields are additive and served only when present.
func ToSnapshot(snap taskcenter.Snapshot) components.TaskSnapshot {
	status := "failed"
	switch snap.Status {
	case taskcenter.StatusQueued:
		status = "queued"
	case taskcenter.StatusRunning:
		status = "running"
	case taskcenter.StatusSucceeded:
		status = "succeeded"
	case taskcenter.StatusFailed:
		status = "failed"
	case taskcenter.StatusCancelRequested:
		status = "cancel_requested"
	case taskcenter.StatusCancelled:
		status = "cancelled"
	case taskcenter.StatusInterrupted:
		status = "interrupted"
	}
	stats := make([]components.TaskStat, 0, len(snap.Stats))
	for _, s := range snap.Stats {
		stats = append(stats, components.TaskStat{Key: s.Key, Label: s.Label, Value: s.Value})
	}
	errs := make([]components.TaskError, 0, len(snap.Errors))
	for _, e := range snap.Errors {
		errs = append(errs, components.TaskError{Line: e.Line, Message: e.Message})
	}
	return components.Normalize(components.TaskSnapshot{
		Status:            status,
		Total:             snap.Total,
		Done:              snap.Done,
		Stats:             stats,
		Errors:            errs,
		ErrorTotal:        snap.ErrorTotal,
		ID:                snap.ID,
		Module:            snap.Module,
		Type:              snap.Type,
		Title:             snap.Title,
		OwnerID:           snap.OwnerID,
		OwnerName:         snap.OwnerName,
		Message:           snap.Message,
		CancelReason:      snap.CancelReason,
		CreatedAt:         formatTime(snap.CreatedAt),
		UpdatedAt:         formatTime(snap.UpdatedAt),
		StartedAt:         formatTimePtr(snap.StartedAt),
		FinishedAt:        formatTimePtr(snap.FinishedAt),
		CancelRequestedAt: formatTimePtr(snap.CancelRequestedAt),
	})
}

// Stats converts a standalone taskcenter.Stat slice for initial page rendering.
func Stats(stats []taskcenter.Stat) []components.TaskStat {
	out := make([]components.TaskStat, 0, len(stats))
	for _, s := range stats {
		out = append(out, components.TaskStat{Key: s.Key, Label: s.Label, Value: s.Value})
	}
	return out
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func formatTimePtr(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
