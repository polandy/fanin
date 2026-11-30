package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// afterMerge records the merge, lifts the ci hold the task fixed and runs the hook; the PR counts as merged
// whatever the hook does (SCENARIOS MG-4).
func (s *Scheduler) afterMerge(ctx context.Context, j mergeJob, fixFor string) mergeEnd {
	detail := MergedDetail + j.ref()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: detail}); err != nil {
			return err
		}
		if fixFor != "" {
			if err := tx.LiftHold(ctx, fixFor); err != nil {
				return err
			}
		}
		return tx.SetTaskState(ctx, j.run.TaskID, model.TaskPostMerge, detail)
	})
	if err != nil {
		return mergeEnd{err: fmt.Errorf("record the merge of %s: %w", j.run.TaskID, err)}
	}
	var lift string
	if fixFor != "" {
		if lift, err = s.ciFixed(ctx, j, fixFor); err != nil {
			return mergeEnd{err: err}
		}
	}
	return s.runHook(ctx, j, lift)
}

// runHook runs the post-merge hook of a recorded merge; lift names the ci hold the merge lifted.
func (s *Scheduler) runHook(ctx context.Context, j mergeJob, lift string) mergeEnd {
	detail := MergedDetail + j.ref()
	kind, stopped := hookHold(j.p)
	err := s.d.Hook.Run(ctx, hook.Request{Project: j.p.Name, Task: j.run.TaskID, PR: j.pr, Command: j.p.PostMergeHook,
		Dir: s.d.StateDir, Hold: kind, Timeout: j.p.PostMergeHookTimeout.Std()})
	var failed *hook.FailedError
	switch {
	case errors.As(err, &failed):
		detail = hookFailedDetail(j, "post-merge hook failed: "+failed.LastLine, stopped, failed.HoldID)
		note := notify.Note{Project: j.p.Name, TaskID: j.run.TaskID, Text: detail}
		s.note(ctx, s.logFor(j.p.Name, j.run.TaskID, j.run.ID), j.run, note)
	case err != nil:
		return mergeEnd{err: fmt.Errorf("post-merge hook of %s: %w", j.run.TaskID, err)}
	}
	return mergeEnd{merged: detail + lift}
}

// mergeDone ends the merged run and task with detail, closes the pane and cleans up after the merge (SCENARIOS
// MG-7); neither step can undo the record.
func (s *Scheduler) mergeDone(ctx context.Context, j mergeJob, detail string) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, j.run.ID, model.RunSucceeded, detail); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, j.run.TaskID, model.TaskDone, detail)
	})
	if err != nil {
		return fmt.Errorf("end merged task %s: %w", j.run.TaskID, err)
	}
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	log.InfoContext(ctx, "sched: "+detail)
	s.unwatch(j.run.ID)
	h := handle(j.p.Name, j.run)
	safego.Go(ctx, log, func(ctx context.Context) {
		err := s.d.Runtime.Stop(ctx, h)
		var cleanErr error
		if s.d.Cleaner != nil {
			cleanErr = s.d.Cleaner.Cleanup(ctx, j.p, j.pr)
		}
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				log.ErrorContext(ctx, closeByHand, "agent", h.Agent, "pane", h.Pane, "err", err)
			}
			if cleanErr != nil {
				log.WarnContext(ctx, CleanupFailed, "pr", j.ref(), "err", cleanErr)
			}
		})
	})
	return nil
}

// hookFailedDetail is the owner detail of a merge whose hook failed with why; stopped is what hold holds.
func hookFailedDetail(j mergeJob, why, stopped, hold string) string {
	return fmt.Sprintf("%s%s: %s; %s held for all slots until 'fanin hold lift %s'", MergeErrorDetail, j.ref(), why,
		stopped, hold)
}
