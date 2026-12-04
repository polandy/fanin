package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// MergeDroppedLog is logged for a merge whose task left gating before it took the lock (SCENARIOS OA-8).
const MergeDroppedLog = "sched: merge dropped, the task is no longer gating"

// paneCloseByHand is logged when the pane of an ended run cannot be closed.
const paneCloseByHand = "sched: cannot close the pane of an ended run; close it by hand"

// cancelled drops what the loop keeps for a cancelled task, closes its worker's pane and frees a merge lock it
// left; a merge in flight drops itself under the lock (SCENARIOS OA-8).
func (s *Scheduler) cancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of cancelled task %s: %w", id, err)
	}
	var last *model.Run
	if len(runs) > 0 {
		last = &runs[len(runs)-1]
	}
	return s.drop(ctx, p, id, last)
}

// resumed drops what the loop keeps for a task the owner resumed and closes the pane of the run the resume ended
// (SCENARIOS OA-11).
func (s *Scheduler) resumed(ctx context.Context, p config.Project, ev model.Event) error {
	if ev.RunID == "" {
		return s.drop(ctx, p, ev.TaskID, nil)
	}
	run, err := s.d.Store.Run(ctx, ev.RunID)
	if err != nil {
		return fmt.Errorf("sched: read run %s of resumed task %s: %w", ev.RunID, ev.TaskID, err)
	}
	return s.drop(ctx, p, ev.TaskID, &run)
}

// drop forgets the loop's state of task id, closes the pane of run if any and frees a merge lock the task left.
func (s *Scheduler) drop(ctx context.Context, p config.Project, id model.TaskID, run *model.Run) error {
	delete(s.held, id)
	delete(s.goAgain, id)
	delete(s.readyHead, id)
	delete(s.goHead, id)
	delete(s.policyRefused, id)
	delete(s.reviewed, id)
	delete(s.reviewFails, id)
	delete(s.gates, id)
	if run != nil {
		if stop := s.spawning[run.ID]; stop != nil {
			stop()
		}
	}
	if run != nil && run.Worker.Pane != "" {
		s.closePane(ctx, p, *run)
	}
	if merging, err := s.hasLease(ctx, id, model.LeaseMerge); err != nil || merging {
		return err
	}
	err := s.d.Store.ReleaseLock(ctx, p.Name, string(id))
	if err != nil && !errors.Is(err, store.ErrLockNotHeld) {
		return fmt.Errorf("sched: release the merge lock of task %s: %w", id, err)
	}
	return nil
}

// closePane stops the worker of an ended run off the loop.
func (s *Scheduler) closePane(ctx context.Context, p config.Project, run model.Run) {
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.unwatch(run.ID)
	h := handle(p.Name, run)
	safego.Go(ctx, log, func(ctx context.Context) {
		err := s.d.Runtime.Stop(ctx, h)
		s.post(ctx, func(ctx context.Context) {
			if err != nil && ctx.Err() == nil {
				log.ErrorContext(ctx, paneCloseByHand, "agent", h.Agent, "pane", h.Pane, "err", err)
			}
		})
	})
}

// gone reports whether the task has ended, so a result that comes back for it records nothing; an unreadable
// task is a failed step and counts as gone.
func (s *Scheduler) gone(ctx context.Context, id model.TaskID) bool {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		s.fail(ctx, fmt.Errorf("sched: read task %s: %w", id, err))
		return true
	}
	return task.State.Terminal()
}

// askLive asks the owner about run unless its task already ended; an unreadable task is an error.
func (s *Scheduler) askLive(ctx context.Context, p config.Project, run model.Run, detail string) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State.Terminal() {
		return nil
	}
	return s.askOwner(ctx, p, run, detail)
}

// mergeDropped stops a merge whose task left gating, as by a cancel, before the merge took the lock.
func (s *Scheduler) mergeDropped(ctx context.Context, j mergeJob) (mergeEnd, bool) {
	task, err := s.d.Store.Task(ctx, j.run.TaskID)
	if err != nil {
		return mergeEnd{err: fmt.Errorf("read task %s under the lock: %w", j.run.TaskID, err)}, true
	}
	if task.State == model.TaskGating {
		return mergeEnd{}, false
	}
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, MergeDroppedLog, "pr", j.ref(), "state", task.State)
	return mergeEnd{}, true
}
