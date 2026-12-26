package sched

import (
	"context"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// HookCutOffLine is the last line of a post-merge hook a fanind stop cut off (SCENARIOS SP-18).
const HookCutOffLine = "post-merge hook cut off by a fanind restart; the deploy state is unknown"

// The log line and the task detail of a task the restart could not resume because a row is missing (SCENARIOS BR-20).
const (
	ResumeStoppedLog    = "sched: task not resumed, a row is missing; the other tasks start"
	ResumeStoppedDetail = "not resumed after the restart: "
)

// ErrPhaseMismatch is a stored task phase that does not belong to the task's state: the restart cannot resume it.
var ErrPhaseMismatch = errors.New("sched: stored task phase does not match the task state")

// resumeLoop restores the stored loop state of every open task and resumes each by its stored phase
// (SCENARIOS SP-18, RP-50); tasks and armed are the open tasks and the armed timers at the start.
func (s *Reconciler) resumeLoop(ctx context.Context, tasks []model.Task, armed []store.Timer) error {
	rows, err := s.d.Store.LoopStates(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the loop states: %w", err)
	}
	loops := map[model.TaskID]store.LoopState{}
	for _, l := range rows {
		s.host.savedLoops()[l.TaskID], loops[l.TaskID] = l, l
	}
	phases, err := s.d.Store.TaskPhases(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: %w", err)
	}
	for _, t := range tasks {
		p, ok := s.host.project(t.Project)
		if !ok {
			continue
		}
		l := loops[t.ID]
		if err := s.host.restoreLoop(t.ID, l); err != nil {
			return err
		}
		// The run resume before may have moved the task: its stored state is read with its phase.
		sp := phases[t.ID]
		t.State = sp.State
		row := resumeRow{phase: sp.Phase, loop: l, gateArmed: gateArmed(t.ID, armed)}
		if row.phase == "" {
			row.phase = DerivePhase(t, l, nil)
		}
		if err := s.resumeTask(ctx, p, t, row); err != nil {
			err = fmt.Errorf("sched: resume task %s: %w", t.ID, err)
			if !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if err := s.stopResumed(ctx, p, t.ID, err); err != nil {
				return err
			}
		}
	}
	return nil
}

// stopResumed pauses task id, whose resume missed a row, with cause as its reason, so the others start; a merged one
// goes to needs_owner and one that already waits on the owner stays. The start then asks the owner (SCENARIOS BR-20).
func (s *Reconciler) stopResumed(ctx context.Context, p config.Project, id model.TaskID, cause error) error {
	s.logFor(p.Name, id, "").ErrorContext(ctx, ResumeStoppedLog, "err", cause)
	t, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: stop the resume of %s: %w", id, err)
	}
	state := model.TaskPaused
	if t.State == model.TaskPostMerge {
		state = model.TaskNeedsOwner
	}
	if movable := t.State.CanTransition(state) == nil; !movable {
		return nil
	}
	runs, err := s.d.Store.Runs(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: stop the resume of %s: read the runs: %w", id, err)
	}
	if len(runs) == 0 {
		return cause
	}
	return s.host.toOwner(ctx, p, runs[len(runs)-1], state, model.StopOther, ResumeStoppedDetail+cause.Error())
}

// resumeTask runs the next action of task t's stored phase; a phase of another state is ErrPhaseMismatch.
func (s *Reconciler) resumeTask(ctx context.Context, p config.Project, t model.Task, r resumeRow) error {
	if r.phase.State() != t.State {
		return fmt.Errorf("%w: phase %q belongs to state %q, the task is %q; the store's phase write was skipped",
			ErrPhaseMismatch, r.phase, r.phase.State(), t.State)
	}
	act, err := planResume(r)
	if err != nil {
		return err
	}
	switch act {
	case resumeNothing:
		return nil
	case resumeTakeResult:
		return s.resumeResult(ctx, p, t)
	case resumeOwnerWait:
		return s.host.resumeBlocked(ctx, p, t)
	case resumeHookEnd:
		return s.resumePostMerge(ctx, p, t)
	}
	return s.resumeGating(ctx, p, t, r, act)
}

// lastPR is the latest run of a task and the job of its PR (mergePR).
func (s *Reconciler) lastPR(ctx context.Context, p config.Project, t model.Task) (mergeJob, bool, error) {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return mergeJob{}, false, fmt.Errorf("read the runs: %w", err)
	}
	run, pr, ok := mergePR(t, runs)
	if !ok {
		return mergeJob{}, false, nil
	}
	return mergeJob{p: p, run: run, pr: pr, shape: t.Shape, regate: true}, true, nil
}

// resumeGating runs a gating task's action on its last PR; a task whose runs name none is ungated.
func (s *Reconciler) resumeGating(ctx context.Context, p config.Project, t model.Task, r resumeRow,
	act resumeAction) error {
	j, ok, err := s.lastPR(ctx, p, t)
	if err != nil {
		return err
	}
	if !ok {
		runs, err := s.d.Store.Runs(ctx, t.ID)
		if err != nil {
			return fmt.Errorf("read the runs: %w", err)
		}
		return s.host.ungated(ctx, p, t, runs)
	}
	switch act {
	case resumeMergeAgain:
		if err := s.releaseStale(ctx, p, t.ID); err != nil {
			return err
		}
		j.resume = resumeMerge
		return s.host.beginMerge(ctx, j)
	case resumeHeldMerge:
		s.host.heldMerges()[t.ID] = j
		return s.host.heldStill(ctx, j)
	case resumeFirstRead:
		unread, err := s.readCutOff(ctx, t.ID)
		if err != nil {
			return err
		}
		if unread && !r.gateArmed {
			s.resumedGate(ctx, t.ID, "gate read cut off before its phase was stored")
			return s.host.gateTurn(ctx, p, j.run, j.pr)
		}
		return s.goWhileDown(ctx, p, t)
	case resumeGateTimer:
		return nil
	}
	s.resumedGate(ctx, t.ID, "phase "+string(r.phase)+" without a gate timer")
	return s.host.gateTurn(ctx, p, j.run, j.pr)
}

// resumedGate logs why a restart starts the gate turn of task id.
func (s *Reconciler) resumedGate(ctx context.Context, id model.TaskID, reason string) {
	s.d.Log.InfoContext(ctx, "sched: gate resumed", "task_id", id, "reason", reason)
}

// gateArmed reports whether a gate timer of task id is armed: its read then follows when it fires.
func gateArmed(id model.TaskID, armed []store.Timer) bool {
	for _, t := range armed {
		if t.TaskID == id && gateTimer(t.Kind) {
			return true
		}
	}
	return false
}

// releaseStale frees the merge lock the task's own cut-off merge left.
func (s *Reconciler) releaseStale(ctx context.Context, p config.Project, id model.TaskID) error {
	err := s.d.Store.ReleaseLock(ctx, p.Name, string(id))
	if err != nil && !errors.Is(err, store.ErrLockNotHeld) {
		return fmt.Errorf("release the stale merge lock: %w", err)
	}
	return nil
}

// resumePostMerge ends a merged task by what its hook recorded in the task's facts; a hook that never started runs
// now, one a stop cut off counts as failed and keeps its hold.
func (s *Reconciler) resumePostMerge(ctx context.Context, p config.Project, t model.Task) error {
	j, ok, err := s.lastPR(ctx, p, t)
	if err != nil || !ok {
		return err
	}
	f, err := s.d.Store.DecisionFacts(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the facts: %w", err)
	}
	j.mergedHead, j.hookStarts = f.MergedHead, f.HookStarts
	merged := MergedDetail + j.ref()
	switch {
	case f.HookStatus == model.EventHookFailed:
		return s.host.mergeDone(ctx, j, MergeErrorDetail+j.ref()+": "+f.HookDetail)
	case f.HookStatus == model.EventHookFinished:
		return s.host.mergeDone(ctx, j, merged)
	case f.HookStatus == model.EventHookStarted:
		return s.hookEnded(ctx, j)
	case p.PostMergeHook == "":
		return s.host.mergeDone(ctx, j, merged)
	}
	if err := s.releaseStale(ctx, p, t.ID); err != nil {
		return err
	}
	j.resume = resumeHook
	return s.host.beginMerge(ctx, j)
}

// mergedBefore ends a resumed merge whose PR the forge already shows merged: it goes to post_merge, never to RED.
func (s *Reconciler) mergedBefore(ctx context.Context, j mergeJob, fixFor string) (mergeEnd, bool) {
	if s.d.Gates == nil {
		return mergeEnd{owner: MergeErrorDetail + j.ref() + ": " + GateUnreadNote}, true
	}
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	var pr forge.PR
	if err == nil {
		pr, err = r.PR(ctx, target.Repo, target.Number)
	}
	if err != nil {
		if _, limited := forge.RateLimitUntil(err); limited {
			return mergeEnd{pending: true, limited: true}, true
		}
		return mergeEnd{owner: fmt.Sprintf("%s%s: merge state unreadable after a restart: %v", MergeErrorDetail,
			j.ref(), err)}, true
	}
	if pr.State != forge.StateMerged {
		return mergeEnd{}, false
	}
	return s.host.afterMerge(ctx, j, fixFor, pr.HeadSHA), true
}
