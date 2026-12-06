package sched

import (
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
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

// handle is the runtime handle of the run's stored worker.
func handle(project string, run model.Run) runtime.RunHandle {
	return runtime.RunHandle{TaskID: run.TaskID, RunID: run.ID, Project: project, Host: run.Worker.Host,
		Agent: run.Worker.Agent, Workspace: run.Worker.Workspace, Tab: run.Worker.Tab, Pane: run.Worker.Pane,
		Runtime: run.Worker.Runtime}
}
