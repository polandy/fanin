package sched

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// hookEnded ends a merged task whose hook a stop interrupted by the result file the hook left: an outcome is
// recorded once as a live end would be, none runs a first attempt once more when a retry is due, and otherwise
// none or a malformed one is a cut-off hook (SCENARIOS RP-24, RP-25, RP-26).
func (s *Reconciler) hookEnded(ctx context.Context, j mergeJob) error {
	path, ok := s.hookResults[j.run.TaskID]
	delete(s.hookResults, j.run.TaskID)
	if !ok {
		return s.hookCutOff(ctx, j)
	}
	log := s.host.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	o, err := hook.ReadOutcome(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.WarnContext(ctx, "sched: hook result file unreadable, the hook counts as cut off", "err", err)
			return s.hookCutOff(ctx, j)
		}
		if j.p.Hook.Retry && j.hookStarts == hook.FirstAttempt && j.mergedHead != "" {
			return s.hookRetry(ctx, j)
		}
		return s.hookCutOff(ctx, j)
	}
	id, err := s.runningHold(ctx, j)
	if err != nil {
		return err
	}
	if id == "" {
		return s.host.mergeDone(ctx, j, MergedDetail+j.ref())
	}
	kind, stopped := hookHold(j.p)
	err = hook.Record(ctx, s.d.Store, hook.Request{Project: j.p.Name, Task: j.run.TaskID, PR: j.pr,
		Command: j.p.PostMergeHook, Dir: s.d.StateDir, Hold: kind}, id, o, nil)
	var failed *hook.FailedError
	switch {
	case errors.As(err, &failed):
		detail := hookFailedDetail(j, "post-merge hook failed: "+failed.LastLine, stopped, id)
		s.host.note(ctx, log, j.run, notify.Note{Project: j.p.Name, TaskID: j.run.TaskID, Text: detail})
		return s.host.mergeDone(ctx, j, detail)
	case err != nil:
		return fmt.Errorf("record the hook result of %s: %w", j.ref(), err)
	}
	log.InfoContext(ctx, "sched: hook result applied after a restart", "pr", j.pr, "exit_code", o.ExitCode)
	return s.host.mergeDone(ctx, j, MergedDetail+j.ref())
}

// runningHold is the id of the running hold of j's hook; "" when the owner lifted it.
func (s *Reconciler) runningHold(ctx context.Context, j mergeJob) (string, error) {
	holds, err := s.d.Store.Holds(ctx, j.p.Name)
	if err != nil {
		return "", fmt.Errorf("read the holds of %s: %w", j.p.Name, err)
	}
	for _, h := range holds {
		if h.Reason == hook.RunningReason(j.pr) {
			return h.ID, nil
		}
	}
	return "", nil
}

// hookCutOff records the hook a stop cut off as failed and tells the owner; its running hold and the stale lock
// stay (SCENARIOS MG-5). A hold the owner lifted meanwhile ends the task merged.
func (s *Reconciler) hookCutOff(ctx context.Context, j mergeJob) error {
	id, err := s.runningHold(ctx, j)
	if err != nil {
		return err
	}
	if id == "" {
		return s.host.mergeDone(ctx, j, MergedDetail+j.ref())
	}
	failed := &hook.FailedError{Project: j.p.Name, PR: j.pr, HoldID: id, LastLine: HookCutOffLine}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventHookFailed, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: failed.Error()})
		return err
	})
	if err != nil {
		return fmt.Errorf("record the cut-off hook: %w", err)
	}
	_, stopped := hookHold(j.p)
	detail := hookFailedDetail(j, HookCutOffLine, stopped, id)
	s.host.note(ctx, s.host.logFor(j.p.Name, j.run.TaskID, j.run.ID), j.run, notify.Note{Project: j.p.Name,
		TaskID: j.run.TaskID, Text: detail})
	return s.host.mergeDone(ctx, j, detail)
}

// hookRetry runs the first attempt of j's hook a stop cut off once more under the lock, keeping its running hold; a
// hold the owner lifted meanwhile ends the task merged (SCENARIOS RP-26).
func (s *Reconciler) hookRetry(ctx context.Context, j mergeJob) error {
	id, err := s.runningHold(ctx, j)
	if err != nil {
		return err
	}
	if id == "" {
		return s.host.mergeDone(ctx, j, MergedDetail+j.ref())
	}
	if err := s.releaseStale(ctx, j.p, j.run.TaskID); err != nil {
		return err
	}
	s.host.logFor(j.p.Name, j.run.TaskID, j.run.ID).InfoContext(ctx, "sched: post-merge hook cut off by a restart runs "+
		"once more", "pr", j.pr, "hook_run_id", hook.RunID(j.run.TaskID, j.mergedHead), "attempt", hook.RetryAttempt)
	j.resume, j.hookAttempt, j.hookHold = resumeHook, hook.RetryAttempt, id
	return s.host.beginMerge(ctx, j)
}
