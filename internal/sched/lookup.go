package sched

import (
	"log/slog"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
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

// ownTimer reports whether the scheduler arms and fires timers of kind.
func ownTimer(kind string) bool {
	return kind == TimerStall || kind == TimerTimeout || kind == TimerAwait || kind == TimerCIHold || kind == TimerBaseWatch || kind == TimerHeadRetry || kind == TimerAutoResume || kind == TimerForgeOutage || kind == TimerSpawnRetry || gateTimer(kind)
}

// hasAnyPrefix reports whether s starts with one of prefixes.
func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// gateTimer reports whether kind is a timer the gate arms.
func gateTimer(kind string) bool {
	return kind == gate.TimerRetry || kind == gate.TimerWait || kind == gate.TimerSettle || kind == gate.TimerPoll ||
		kind == TimerForgeOutage
}
