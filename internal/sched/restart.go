package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// HookCutOffLine is the last line of a post-merge hook a fanind stop cut off (SCENARIOS SP-18).
const HookCutOffLine = "post-merge hook cut off by a fanind restart; the deploy state is unknown"

// The gate work in flight a task's loop state names.
const (
	loopReading  = "reading"
	loopChecking = "checking"
)

// flushLoop writes the loop state of every task whose state changed since the last write, in one transaction,
// and drops the state of a task that has none left (SCENARIOS SP-18).
func (s *Scheduler) flushLoop(ctx context.Context) error {
	if ctx.Err() != nil {
		return nil //nolint:nilerr // a stop by ctx writes nothing: the row keeps what was in flight
	}
	set, drop, err := s.loopChanges()
	if err != nil {
		return err
	}
	if len(set) == 0 && len(drop) == 0 {
		return s.saveCursors(ctx)
	}
	return s.commitLoop(ctx, set, drop, nil)
}

// transition commits fn together with the loop state changed since the last write, so the gate, merge and review
// state a transition belongs to lands in its transaction (SCENARIOS SP-18). Call it on the loop only.
func (s *Scheduler) transition(ctx context.Context, fn func(ctx context.Context, tx *store.Tx) error) error {
	set, drop, err := s.loopChanges()
	if err != nil {
		return err
	}
	return s.commitLoop(ctx, set, drop, fn)
}

// commitLoop runs fn, when set, and writes set, drops drop and the moved event cursors in one transaction; the
// saved state follows the commit.
func (s *Scheduler) commitLoop(ctx context.Context, set []store.LoopState, drop []model.TaskID,
	fn func(ctx context.Context, tx *store.Tx) error) error {
	cursors := s.cursorChanges()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if fn != nil {
			if err := fn(ctx, tx); err != nil {
				return err
			}
		}
		for project, seq := range cursors {
			if err := tx.SetEventCursor(ctx, project, seq); err != nil {
				return fmt.Errorf("sched: write the event cursors: %w", err)
			}
		}
		for _, l := range set {
			if err := tx.SetLoopState(ctx, l); err != nil {
				return fmt.Errorf("sched: write the loop states: %w", err)
			}
		}
		for _, id := range drop {
			if err := tx.DropLoopState(ctx, id); err != nil {
				return fmt.Errorf("sched: write the loop states: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, l := range set {
		s.saved[l.TaskID] = l
	}
	for project, seq := range cursors {
		s.savedCursors[project] = seq
	}
	for _, id := range drop {
		delete(s.saved, id)
	}
	return nil
}

// loopChanges returns the loop states that differ from the stored ones and the tasks whose state is gone.
func (s *Scheduler) loopChanges() ([]store.LoopState, []model.TaskID, error) {
	ids := map[model.TaskID]bool{}
	for id := range s.gates {
		ids[id] = true
	}
	for id := range s.goAgain {
		ids[id] = true
	}
	for _, a := range s.inflight {
		ids[a.lease.TaskID] = true
	}
	for id := range s.busy {
		ids[id] = true
	}
	for _, m := range []map[model.TaskID]string{s.reviewed, s.readyHead, s.goHead, s.heads.gated} {
		for id := range m {
			ids[id] = true
		}
	}
	for id := range s.held {
		ids[id] = true
	}
	for id := range s.reviewFails {
		ids[id] = true
	}
	for id := range s.repairs {
		ids[id] = true
	}
	for id := range s.saved {
		ids[id] = true
	}
	var set []store.LoopState
	var drop []model.TaskID
	for id := range ids {
		l, err := s.loopState(id)
		if err != nil {
			return nil, nil, err
		}
		old, had := s.saved[id]
		switch {
		// A row read back empty (its flags went with the phase, RP-52) is dropped.
		case had && sameLoop(l, old) && !emptyLoop(l):
		case emptyLoop(l) && had:
			drop = append(drop, id)
		case !emptyLoop(l):
			set = append(set, l)
		}
	}
	return set, drop, nil
}

// loopState is what the loop keeps of task id now.
func (s *Scheduler) loopState(id model.TaskID) (store.LoopState, error) {
	_, held := s.held[id]
	l := store.LoopState{TaskID: id, ReviewHead: s.reviewed[id], Held: held, GoStands: s.goAgain[id],
		Merging: s.inFlight(id, model.LeaseMerge) || s.waiting(id, model.LeaseMerge), ReadyHead: s.readyHead[id], GoHead: s.goHead[id],
		GatedHead:      s.heads.gated[id],
		ReviewFailHead: s.reviewFails[id].head, ReviewFails: s.reviewFails[id].n,
		Repairs: s.repairs[id]}
	if st, ok := s.gates[id]; ok {
		raw, err := json.Marshal(st)
		if err != nil {
			return l, fmt.Errorf("sched: encode the gate state of %s: %w", id, err)
		}
		l.Gate = raw
	}
	switch {
	case s.busy[id] != turnIdle:
		l.Phase = loopReading
	case s.inFlight(id, model.LeasePreGo) || s.waiting(id, model.LeasePreGo):
		l.Phase = loopChecking
	}
	return l, nil
}

// ErrPhaseMismatch is a stored task phase that does not belong to the task's state: the restart cannot resume it.
var ErrPhaseMismatch = errors.New("sched: stored task phase does not match the task state")

// resumeLoop restores the stored loop state of every open task and resumes each by its stored phase
// (SCENARIOS SP-18, RP-50); tasks and armed are the open tasks and the armed timers at the start.
func (s *Scheduler) resumeLoop(ctx context.Context, tasks []model.Task, armed []store.Timer) error {
	rows, err := s.d.Store.LoopStates(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the loop states: %w", err)
	}
	loops := map[model.TaskID]store.LoopState{}
	for _, l := range rows {
		s.saved[l.TaskID], loops[l.TaskID] = l, l
	}
	phases, err := s.d.Store.TaskPhases(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: %w", err)
	}
	for _, t := range tasks {
		p, ok := s.project(t.Project)
		if !ok {
			continue
		}
		l := loops[t.ID]
		if err := s.restoreLoop(t.ID, l); err != nil {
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
			return fmt.Errorf("sched: resume task %s: %w", t.ID, err)
		}
	}
	return nil
}

// restoreLoop puts the stored loop state l of task id back into the loop's maps.
func (s *Scheduler) restoreLoop(id model.TaskID, l store.LoopState) error {
	if l.Gate != nil {
		var st gate.State
		if err := json.Unmarshal(l.Gate, &st); err != nil {
			return fmt.Errorf("sched: resume: decode the gate state of %s: %w", id, err)
		}
		s.gates[id] = st
	}
	if l.ReviewHead != "" {
		s.reviewed[id] = l.ReviewHead
	}
	if l.GoStands {
		s.goAgain[id] = true
	}
	if l.ReadyHead != "" {
		s.readyHead[id] = l.ReadyHead
	}
	if l.GoHead != "" {
		s.goHead[id] = l.GoHead
	}
	if l.GatedHead != "" {
		s.heads.gated[id] = l.GatedHead
	}
	if len(l.Repairs) > 0 {
		s.repairs[id] = l.Repairs
	}
	if l.ReviewFails > 0 {
		s.reviewFails[id] = reviewFails{head: l.ReviewFailHead, n: l.ReviewFails}
	}
	return nil
}

// resumeTask runs the next action of task t's stored phase; a phase of another state is ErrPhaseMismatch.
func (s *Scheduler) resumeTask(ctx context.Context, p config.Project, t model.Task, r resumeRow) error {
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
		return s.resumeBlocked(ctx, p, t)
	case resumeHookEnd:
		return s.resumePostMerge(ctx, p, t)
	}
	return s.resumeGating(ctx, p, t, r, act)
}

// lastPR is the latest run of a task and its job when that run reported a PR.
func (s *Scheduler) lastPR(ctx context.Context, p config.Project, t model.Task) (mergeJob, bool, error) {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return mergeJob{}, false, fmt.Errorf("read the runs: %w", err)
	}
	run, pr, ok := gatedPR(runs)
	if !ok {
		return mergeJob{}, false, nil
	}
	return mergeJob{p: p, run: run, pr: pr, shape: t.Shape, regate: true}, true, nil
}

// resumeGating runs a gating task's action on its last PR; a task whose runs name none is ungated.
func (s *Scheduler) resumeGating(ctx context.Context, p config.Project, t model.Task, r resumeRow,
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
		return s.ungated(ctx, p, t, runs)
	}
	switch act {
	case resumeMergeAgain:
		if err := s.releaseStale(ctx, p, t.ID); err != nil {
			return err
		}
		j.resume = resumeMerge
		return s.beginMerge(ctx, j)
	case resumeHeldMerge:
		s.held[t.ID] = j
		return s.heldStill(ctx, j)
	case resumeFirstRead:
		unread, err := s.readCutOff(ctx, t.ID)
		if err != nil {
			return err
		}
		if unread && !r.gateArmed {
			s.resumedGate(ctx, t.ID, "gate read cut off before its phase was stored")
			return s.gateTurn(ctx, p, j.run, j.pr)
		}
		return s.goWhileDown(ctx, p, t)
	case resumeGateTimer:
		return nil
	}
	s.resumedGate(ctx, t.ID, "phase "+string(r.phase)+" without a gate timer")
	return s.gateTurn(ctx, p, j.run, j.pr)
}

// resumedGate logs why a restart starts the gate turn of task id.
func (s *Scheduler) resumedGate(ctx context.Context, id model.TaskID, reason string) {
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
func (s *Scheduler) releaseStale(ctx context.Context, p config.Project, id model.TaskID) error {
	err := s.d.Store.ReleaseLock(ctx, p.Name, string(id))
	if err != nil && !errors.Is(err, store.ErrLockNotHeld) {
		return fmt.Errorf("release the stale merge lock: %w", err)
	}
	return nil
}

// resumePostMerge ends a merged task by what its hook recorded in the task's facts; a hook that never started runs
// now, one a stop cut off counts as failed and keeps its hold.
func (s *Scheduler) resumePostMerge(ctx context.Context, p config.Project, t model.Task) error {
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
		return s.mergeDone(ctx, j, MergeErrorDetail+j.ref()+": "+f.HookDetail)
	case f.HookStatus == model.EventHookFinished:
		return s.mergeDone(ctx, j, merged)
	case f.HookStatus == model.EventHookStarted:
		return s.hookEnded(ctx, j)
	case p.PostMergeHook == "":
		return s.mergeDone(ctx, j, merged)
	}
	if err := s.releaseStale(ctx, p, t.ID); err != nil {
		return err
	}
	j.resume = resumeHook
	return s.beginMerge(ctx, j)
}

// mergedBefore ends a resumed merge whose PR the forge already shows merged: it goes to post_merge, never to RED.
func (s *Scheduler) mergedBefore(ctx context.Context, j mergeJob, fixFor string) (mergeEnd, bool) {
	if s.d.Gates == nil {
		return mergeEnd{owner: MergeErrorDetail + j.ref() + ": " + GateUnreadNote}, true
	}
	r, target, err := s.d.Gates.For(ctx, j.p, j.pr)
	var pr forge.PR
	if err == nil {
		pr, err = r.PR(ctx, target.Repo, target.Number)
	}
	if err != nil {
		return mergeEnd{owner: fmt.Sprintf("%s%s: merge state unreadable after a restart: %v", MergeErrorDetail,
			j.ref(), err)}, true
	}
	if pr.State != forge.StateMerged {
		return mergeEnd{}, false
	}
	return s.afterMerge(ctx, j, fixFor, pr.HeadSHA), true
}
