package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// BranchMissingDetail leads the detail of a run and task whose continued branch origin lacks; the branch follows (SCENARIOS SP-41).
const BranchMissingDetail = "branch missing on origin: "

// startFresh ends the run failed, clears the branch origin lacks from its task and queues the task again, so the next
// run gets a new branch from the base. It reports false, with the task's branch kept, for a task with a PR and when
// the store fails (SCENARIOS SP-41).
func (s *Scheduler) startFresh(ctx context.Context, p config.Project, run model.Run) bool {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: read task %s after its branch was missing: %w", run.TaskID, err))
		return false
	}
	if task.PR != 0 || task.Branch == "" {
		return false
	}
	gone := task.Branch
	// launch registered the branch as this run's: the reaper must not delete a local branch of that name.
	if err := s.d.Store.ReleaseResourceAt(ctx, model.ResourceLocalBranch, BranchLocator(p.Path, gone)); err != nil {
		s.fail(ctx, fmt.Errorf("sched: release the local branch %s of %s: %w", gone, run.TaskID, err))
		return false
	}
	detail := BranchMissingDetail + gone + "; starting on a new branch from " + p.Base
	fresh := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		cur, err := tx.Run(ctx, run.ID)
		if err != nil || cur.State.Terminal() {
			return err
		}
		if err := tx.SetRunState(ctx, run.ID, model.RunFailed, detail); err != nil {
			return err
		}
		if err := tx.SetTaskBranch(ctx, run.TaskID, ""); err != nil {
			return err
		}
		fresh = true
		return tx.SetTaskState(ctx, run.TaskID, model.TaskQueued, detail)
	})
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: start %s without its missing branch %s: %w", run.TaskID, gone, err))
		return false
	}
	if !fresh {
		return false
	}
	delete(s.netDown, run.TaskID)
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: the branch to continue is gone, task queued again without it", "branch", gone)
	return true
}

// startsFresh reports whether no worker of the task started since a run found its branch missing, so there is no
// earlier work the next run could continue (SCENARIOS SP-41).
func startsFresh(runs []model.Run, evs []model.Event) bool {
	for _, run := range slices.Backward(runs) {
		if run.Worker.Pane != "" {
			return false
		}
		if slices.ContainsFunc(evs, func(e model.Event) bool {
			return e.Type == model.EventRunState && e.RunID == run.ID && strings.HasPrefix(e.Detail, BranchMissingDetail)
		}) {
			return true
		}
	}
	return false
}
