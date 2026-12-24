package users

import (
	"github.com/your-org/go-web-base/internal/platform/jobs"
	"github.com/your-org/go-web-base/internal/web/taskview"
	"github.com/your-org/go-web-base/webui/components"
)

// toTaskSnapshot is the Base users module adapter to the unified TaskSnapshot
// contract; see internal/web/taskview for the single status mapping table.
func toTaskSnapshot(snap jobs.Snapshot) components.TaskSnapshot {
	return taskview.ToSnapshot(snap)
}

func taskStatsFromJobs(stats []jobs.Stat) []components.TaskStat {
	return taskview.Stats(stats)
}
