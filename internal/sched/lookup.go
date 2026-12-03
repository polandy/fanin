package sched

import (
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// project returns the scheduled project called name.
func (s *Scheduler) project(name string) (config.Project, bool) {
	for _, p := range s.projects {
		if p.Name == name {
			return p, true
		}
	}
	return config.Project{}, false
}

func (s *Scheduler) logFor(project string, task model.TaskID, run model.RunID) *slog.Logger {
	return s.d.Log.With("project", project, "task_id", string(task), "run_id", string(run))
}
