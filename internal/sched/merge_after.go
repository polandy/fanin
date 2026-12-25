package sched

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/store"
)

// afterMerge records the merge of head, lifts the ci hold the task fixed and runs the hook; the PR counts as merged
// whatever the hook does (SCENARIOS MG-4).
func (s *MergeQueue) afterMerge(ctx context.Context, j mergeJob, fixFor, head string) mergeEnd {
	detail := j.mergedDetail()
	j.mergedHead = head
	attrs := model.Attrs{}
	if j.pr > 0 {
		attrs[model.AttrPR] = strconv.Itoa(j.pr)
	}
	if j.mergedHead != "" {
		attrs[model.AttrHead] = j.mergedHead
	}
	if j.diffKnown {
		attrs[model.AttrDiffLines] = strconv.FormatInt(j.diffLines, 10)
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: detail, Attrs: attrs}); err != nil {
			return err
		}
		if err := tx.MarkLearnMerged(ctx, j.run.TaskID, j.mergedHead); err != nil {
			return err
		}
		if _, err := tx.ConfirmMergedDecisions(ctx, j.run.TaskID, j.pr); err != nil {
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
		return mergeEnd{err: fmt.Errorf("record the merge of %s: %w", j.run.TaskID, err), retry: retryRecord, head: head}
	}
	s.host.observeMerge(ctx, j.p.Name, j.run)
	s.host.learnFrom(ctx, j)
	var lift string
	if fixFor != "" {
		if lift, err = s.ciFixed(ctx, j, fixFor); err != nil {
			return mergeEnd{err: err, retry: retryNone}
		}
	}
	return s.runHook(ctx, j, lift)
}

// runHook runs the post-merge hook of a recorded merge; lift names the ci hold the merge lifted.
func (s *MergeQueue) runHook(ctx context.Context, j mergeJob, lift string) mergeEnd {
	detail := j.mergedDetail()
	kind, stopped := hookHold(j.p)
	err := s.d.Hook.Run(ctx, hook.Request{Project: j.p.Name, Task: j.run.TaskID, PR: j.pr, Command: j.p.PostMergeHook,
		Dir: s.d.StateDir, Hold: kind, Timeout: j.p.PostMergeHookTimeout.Std(), Result: s.hookResultPath(j),
		MergeSHA: j.mergedHead, Attempt: j.hookAttempt, HoldID: j.hookHold})
	var failed *hook.FailedError
	switch {
	case errors.As(err, &failed):
		detail = hookFailedDetail(j, "post-merge hook failed: "+failed.LastLine, stopped, failed.HoldID)
		note := notify.Note{Project: j.p.Name, TaskID: j.run.TaskID, Text: detail}
		s.host.note(ctx, s.logFor(j.p.Name, j.run.TaskID, j.run.ID), j.run, note)
	case err != nil:
		return mergeEnd{err: fmt.Errorf("post-merge hook of %s: %w", j.run.TaskID, err), retry: retryNone}
	}
	return mergeEnd{merged: detail + lift}
}

// hookResultPath is the result file of the post-merge hook of j's merge (SCENARIOS RP-24); "" without run files.
func (s *MergeQueue) hookResultPath(j mergeJob) string {
	if s.d.Files == nil {
		return ""
	}
	return filepath.Join(s.d.Files.RunDir(j.run.ID), hook.ResultName(j.pr))
}

// mergeDone ends the merged run and task with detail, closes the pane and cleans up after the merge (SCENARIOS
// MG-7); neither step can undo the record. Then it reads the PRs that wait for the go again (SCENARIOS CF-7).
func (s *MergeQueue) mergeDone(ctx context.Context, j mergeJob, detail string) error {
	err := s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := toSucceeded(ctx, tx, j.run.ID, detail); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, j.run.TaskID, model.TaskDone, detail)
	})
	if err != nil {
		return fmt.Errorf("end merged task %s: %w", j.run.TaskID, err)
	}
	if err := s.host.closeGated(ctx, j.run.TaskID); err != nil {
		return err
	}
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	log.InfoContext(ctx, "sched: "+detail)
	s.host.unwatch(j.run.ID)
	p, err := s.d.onHostOf(ctx, j.p, j.run.TaskID)
	if err != nil {
		return err
	}
	h := handle(j.p.Name, j.run)
	s.host.setClosing(j.run.ID, true)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		err := s.d.Runtime.Stop(ctx, h)
		var cleanErr error
		if s.d.Cleaner != nil {
			cleanErr = s.d.Cleaner.Cleanup(ctx, p, j.run.TaskID, j.pr)
		}
		s.host.post(ctx, func(ctx context.Context) {
			s.host.setClosing(j.run.ID, false)
			if ctx.Err() != nil {
				return
			}
			if err := s.host.markClosed(ctx, j.run, err); err != nil {
				log.ErrorContext(ctx, closeByHand, "agent", h.Agent, "pane", h.Pane, "err", err)
			}
			if cleanErr != nil {
				log.WarnContext(ctx, CleanupFailed, "pr", j.ref(), "err", cleanErr)
			}
		})
	})
	return s.host.readWaiting(ctx, j.p)
}

// hookFailedDetail is the owner detail of a merge whose hook failed with why; stopped is what hold holds.
func hookFailedDetail(j mergeJob, why, stopped, hold string) string {
	return fmt.Sprintf("%s%s: %s; %s held for all slots until 'fanin hold lift %s'", MergeErrorDetail, j.ref(), why,
		stopped, hold)
}

// closedPR settles a PR that is not open: one merged outside fanind ends the task merged, any other goes to the
// owner. The merge state is read off the loop, and so is the lift of the ci hold the task fixed; an unreadable
// state is no verdict (SCENARIOS MG-8).
func (s *MergeQueue) closedPR(ctx context.Context, p config.Project, run model.Run, pr int, why string) error {
	if s.d.CIFixes == nil {
		return s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		merged, err := s.d.CIFixes.Merged(ctx, p, pr)
		var cut *mergeJob
		if err == nil && merged {
			if cut, err = s.cutMerge(ctx, p, run, pr); err == nil && cut == nil {
				err = s.liftFixed(ctx, p, run.TaskID, MergedOutsideDetail+strconv.Itoa(pr))
			}
		}
		s.host.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.host.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err != nil:
				err = s.host.blockAnalysis(ctx, p, run, model.StopGate, fmt.Sprintf("%s; merge state unreadable: %v", why, err))
			case cut != nil:
				err = s.endCutMerge(ctx, *cut)
			case merged:
				err = s.mergedOutside(ctx, p, run, pr)
			default:
				err = s.host.blockAnalysis(ctx, p, run, model.StopOther, why)
			}
			if err != nil {
				s.host.fail(ctx, fmt.Errorf("sched: settle closed #%d of %s: %w", pr, run.TaskID, err))
			}
		})
	})
	return nil
}

// liftFixed lifts the ci hold whose fix task is task, if one stands, like a fix PR merged elsewhere.
func (s *MergeQueue) liftFixed(ctx context.Context, p config.Project, task model.TaskID, why string) error {
	h, ok, err := s.activeCIHold(ctx, p.Name, task)
	if err != nil || !ok {
		return err
	}
	_, err = s.liftBecause(ctx, p, h, why)
	return err
}

// mergedOutside records the merge of the run's PR that somebody else made and ends the task merged; the post-merge
// hook does not run.
func (s *MergeQueue) mergedOutside(ctx context.Context, p config.Project, run model.Run, pr int) error {
	j := mergeJob{p: p, run: run, pr: pr}
	detail := MergedOutsideDetail + strconv.Itoa(pr)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventMerged, Project: p.Name, TaskID: run.TaskID,
			RunID: run.ID, Detail: detail, Attrs: model.Attrs{model.AttrPR: strconv.Itoa(pr)}})
		if err == nil {
			err = tx.MarkLearnMerged(ctx, run.TaskID, "")
		}
		if err == nil {
			_, err = tx.ConfirmMergedDecisions(ctx, run.TaskID, pr)
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("record the outside merge of %s: %w", run.TaskID, err)
	}
	s.host.observeMerge(ctx, p.Name, run)
	return s.mergeDone(ctx, j, detail)
}
