// Package taskview adapts go-web-base's internal jobs snapshot to the public
// webui TaskSnapshot JSON contract. Keeping this conversion in one internal
// package prevents separate pages from drifting in status or null-array rules.
package taskview

import (
	"github.com/your-org/go-web-base/internal/platform/jobs"
	"github.com/your-org/go-web-base/webui/components"
)

// ToSnapshot maps the three real jobs statuses (running, succeeded, failed)
// to the public protocol. Unknown future statuses map to failed rather than
// leaking an unsupported value to task-progress.js. Empty stats/errors become
// non-nil slices so JSON encodes [] instead of null.
func ToSnapshot(snap jobs.Snapshot) components.TaskSnapshot {
	status := "failed"
	switch snap.Status {
	case jobs.StatusRunning:
		status = "running"
	case jobs.StatusSucceeded:
		status = "succeeded"
	case jobs.StatusFailed:
		status = "failed"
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
		Status:     status,
		Total:      snap.Total,
		Done:       snap.Done,
		Stats:      stats,
		Errors:     errs,
		ErrorTotal: snap.ErrorTotal,
	})
}

// Stats converts a standalone jobs.Stat slice for initial page rendering.
func Stats(stats []jobs.Stat) []components.TaskStat {
	out := make([]components.TaskStat, 0, len(stats))
	for _, s := range stats {
		out = append(out, components.TaskStat{Key: s.Key, Label: s.Label, Value: s.Value})
	}
	return out
}
