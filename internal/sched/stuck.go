package sched

import (
	"context"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// stuckAskFailed is logged when the owner cannot be asked about a stuck task; the next start asks again.
const stuckAskFailed = "sched: cannot ask the owner about a stuck task; the next start asks again"

// StuckStartedAnswer closes the stuck question of a queued task that starts on its own, once the task it waited on
// is done (SCENARIOS OA-14).
const StuckStartedAnswer = "task started"

// stopStates are the states in which a task waits on the owner without a run (SCENARIOS OA-13).
var stopStates = []model.TaskState{model.TaskPaused, model.TaskFailed}

// askAllStuck asks the owner once about every stuck task of the scheduled projects (SCENARIOS OA-13).
func (s *Scheduler) askAllStuck(ctx context.Context) {
	if s.d.Owner == nil {
		return
	}
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "err", err)
		return
	}
	for _, t := range tasks {
		if _, ok := s.project(t.Project); ok && (t.State == model.TaskQueued || slices.Contains(stopStates, t.State)) {
			s.askStuck(ctx, t)
		}
	}
}

// onStuck asks the owner about task id once it is stopped or stranded, and about the queued tasks that wait on it
// once it is failed or canceled (SCENARIOS OA-13, OA-14).
func (s *Scheduler) onStuck(ctx context.Context, id model.TaskID) {
	if s.d.Owner == nil {
		return
	}
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "task_id", id, "err", err)
		return
	}
	if task.State == model.TaskQueued || slices.Contains(stopStates, task.State) {
		s.askStuck(ctx, task)
	}
	if task.State != model.TaskFailed && task.State != model.TaskCanceled {
		return
	}
	tasks, err := s.d.Store.ProjectTasks(ctx, task.Project)
	if err != nil {
		s.d.Log.ErrorContext(ctx, stuckAskFailed, "task_id", id, "err", err)
		return
	}
	for _, t := range tasks {
		if t.State == model.TaskQueued && slices.Contains(t.After, id) {
			s.askStuck(ctx, t)
		}
	}
}

// askStuck asks Owner about task, logging a failure.
func (s *Scheduler) askStuck(ctx context.Context, task model.Task) {
	asked, err := s.d.Owner.AskStuck(ctx, task.ID)
	log := s.logFor(task.Project, task.ID, "")
	if err != nil {
		log.ErrorContext(ctx, stuckAskFailed, "err", err)
		return
	}
	if asked {
		log.InfoContext(ctx, "sched: asked the owner about a stuck task", "state", task.State)
	}
}
