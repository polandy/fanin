package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// MergeDroppedLog is logged for a merge whose task left gating before it took the lock (SCENARIOS OA-8).
const MergeDroppedLog = "sched: merge dropped, the task is no longer gating"

// paneCloseByHand is logged when the pane of an ended run cannot be closed.
const paneCloseByHand = "sched: cannot close the pane of an ended run; close it by hand"

// WorkerClosedLog is logged when the worker of an ended run was closed (WD-23).
const WorkerClosedLog = "sched: worker closed"

// cancelled drops what the loop keeps for a cancelled task, closes the pane of every run of it still live and frees
// a merge lock it left; a merge in flight drops itself under the lock (SCENARIOS OA-8, WD-22).
func (s *Scheduler) cancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read the runs of cancelled task %s: %w", id, err)
	}
	if len(runs) == 0 {
		return s.drop(ctx, p, id, nil)
	}
	live, err := s.unclosedRuns()
	if err != nil {
		return err
	}
	for _, run := range runs[:len(runs)-1] {
		if stop := s.spawning[run.ID]; stop != nil {
			stop()
		}
		if live[run.ID] && run.Worker.Pane != "" {
			s.closePane(ctx, p, run)
		}
	}
	return s.drop(ctx, p, id, &runs[len(runs)-1])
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
	s.forgetGo(id)
	delete(s.policyRefused, id)
	s.forgetMoves(id)
	delete(s.scopeChecked, id)
	delete(s.scopeOwed, id)
	delete(s.mergeErr, id)
	delete(s.reviewed, id)
	delete(s.decided, id)
	delete(s.deciding, id)
	s.forgetAgentFails(id)
	delete(s.verified, id)
	delete(s.verifyFails, id)
	delete(s.verifyOut, id)
	delete(s.verifyWaits, id)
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

// closePane stops the worker of an ended run off the loop; a close in flight is not started twice and a failed one
// is retried by the reaper (WD-23).
func (s *Scheduler) closePane(ctx context.Context, p config.Project, run model.Run) {
	if s.closing[run.ID] {
		return
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.unwatch(run.ID)
	h := handle(p.Name, run)
	s.closing[run.ID] = true
	s.goCounted(ctx, log, func(ctx context.Context) {
		err := s.d.Runtime.Stop(ctx, h)
		s.post(ctx, func(ctx context.Context) {
			delete(s.closing, run.ID)
			if ctx.Err() != nil {
				return
			}
			if err := s.markClosed(ctx, run, err); err != nil {
				log.ErrorContext(ctx, paneCloseByHand, "agent", h.Agent, "pane", h.Pane, "err", err)
				return
			}
			log.InfoContext(ctx, WorkerClosedLog, "agent", h.Agent, "pane", h.Pane)
		})
	})
}

// markClosed marks the worker of run closed and releases its pane resource once its stop succeeded, on the loop; a
// failed stop stays unmarked and open for the reaper.
func (s *Scheduler) markClosed(ctx context.Context, run model.Run, stopErr error) error {
	if stopErr != nil {
		return stopErr
	}
	if err := s.d.Files.Closed(run.ID); err != nil {
		return err
	}
	return s.d.Store.ReleaseResourceAt(ctx, model.ResourcePane, run.Worker.Agent)
}

// unclosedRuns is the set of runs whose worker is not marked closed.
func (s *Scheduler) unclosedRuns() (map[model.RunID]bool, error) {
	ids, err := s.d.Files.Live()
	if err != nil {
		return nil, err
	}
	live := make(map[model.RunID]bool, len(ids))
	for _, id := range ids {
		live[id] = true
	}
	return live, nil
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
func (s *Scheduler) askLive(ctx context.Context, p config.Project, run model.Run, cause model.StopCause,
	detail string) error {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", run.TaskID, err)
	}
	if task.State.Terminal() {
		return nil
	}
	return s.askOwner(ctx, p, run, cause, detail)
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
