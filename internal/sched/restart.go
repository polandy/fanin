package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hook"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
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
	for _, m := range []map[model.TaskID]string{s.reviewed, s.readyHead, s.goHead} {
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
		case had && sameLoop(l, old):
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
	l := store.LoopState{TaskID: id, ReviewHead: s.reviewed[id], Held: s.held[id].heldWhy, GoStands: s.goAgain[id],
		Merging: s.inFlight(id, model.LeaseMerge), ReadyHead: s.readyHead[id], GoHead: s.goHead[id],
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
	case s.inFlight(id, model.LeasePreGo):
		l.Phase = loopChecking
	}
	return l, nil
}

// resumeLoop restores the stored loop state of every open task and resumes the gating and post_merge tasks a
// stop cut off (SCENARIOS SP-18); tasks and armed are the open tasks and the armed timers at the start.
func (s *Scheduler) resumeLoop(ctx context.Context, tasks []model.Task, armed []store.Timer) error {
	rows, err := s.d.Store.LoopStates(ctx)
	if err != nil {
		return fmt.Errorf("sched: resume: read the loop states: %w", err)
	}
	loops := map[model.TaskID]store.LoopState{}
	for _, l := range rows {
		s.saved[l.TaskID], loops[l.TaskID] = l, l
	}
	for _, t := range tasks {
		p, ok := s.project(t.Project)
		if !ok {
			continue
		}
		l := loops[t.ID]
		if l.Gate != nil {
			var st gate.State
			if err := json.Unmarshal(l.Gate, &st); err != nil {
				return fmt.Errorf("sched: resume: decode the gate state of %s: %w", t.ID, err)
			}
			s.gates[t.ID] = st
		}
		if l.ReviewHead != "" {
			s.reviewed[t.ID] = l.ReviewHead
		}
		if l.GoStands {
			s.goAgain[t.ID] = true
		}
		if l.ReadyHead != "" {
			s.readyHead[t.ID] = l.ReadyHead
		}
		if l.GoHead != "" {
			s.goHead[t.ID] = l.GoHead
		}
		if len(l.Repairs) > 0 {
			s.repairs[t.ID] = l.Repairs
		}
		if l.ReviewFails > 0 {
			s.reviewFails[t.ID] = reviewFails{head: l.ReviewFailHead, n: l.ReviewFails}
		}
		switch t.State {
		case model.TaskRunning:
			err = s.resumeResult(ctx, p, t)
		case model.TaskGating:
			err = s.resumeGating(ctx, p, t, l, armed)
		case model.TaskPostMerge:
			err = s.resumePostMerge(ctx, p, t)
		}
		if err != nil {
			return fmt.Errorf("sched: resume task %s: %w", t.ID, err)
		}
	}
	return nil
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

// resumeGating starts again the merge, the held merge or the gate read a stop cut off.
func (s *Scheduler) resumeGating(ctx context.Context, p config.Project, t model.Task, l store.LoopState,
	armed []store.Timer) error {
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
	switch {
	case l.Merging:
		if err := s.releaseStale(ctx, p, t.ID); err != nil {
			return err
		}
		j.resume = resumeMerge
		return s.beginMerge(ctx, j)
	case l.Held != "":
		j.heldWhy = l.Held
		s.held[t.ID] = j
		return s.heldStill(ctx, j)
	case l.Phase != "" && !gateArmed(t.ID, armed):
		return s.gateTurn(ctx, p, j.run, j.pr)
	case l.Phase == "" && l.Gate == nil && !l.GoStands:
		unread, err := s.readCutOff(ctx, t.ID)
		if err != nil {
			return err
		}
		if unread && !gateArmed(t.ID, armed) {
			return s.gateTurn(ctx, p, j.run, j.pr)
		}
		return s.goWhileDown(ctx, p, t)
	}
	return nil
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

// resumePostMerge ends a merged task by what its hook recorded; a hook that never started runs now, one a stop
// cut off counts as failed and keeps its hold.
func (s *Scheduler) resumePostMerge(ctx context.Context, p config.Project, t model.Task) error {
	j, ok, err := s.lastPR(ctx, p, t)
	if err != nil || !ok {
		return err
	}
	evs, err := s.d.Store.Events(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	var started, ended *model.Event
	for i, ev := range evs {
		switch ev.Type {
		case model.EventMerged:
			started, ended = nil, nil
		case model.EventHookStarted:
			started, ended = &evs[i], nil
		case model.EventHookFinished, model.EventHookFailed:
			ended = &evs[i]
		}
	}
	merged := MergedDetail + j.ref()
	switch {
	case ended != nil && ended.Type == model.EventHookFailed:
		return s.mergeDone(ctx, j, MergeErrorDetail+j.ref()+": "+ended.Detail)
	case ended != nil:
		return s.mergeDone(ctx, j, merged)
	case started != nil:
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

// hookEnded ends a merged task whose hook a stop interrupted by the result file the hook left: an outcome is
// recorded once as a live end would be, none or a malformed one is a cut-off hook (SCENARIOS RP-24, RP-25).
func (s *Scheduler) hookEnded(ctx context.Context, j mergeJob) error {
	path, ok := s.hookResults[j.run.TaskID]
	delete(s.hookResults, j.run.TaskID)
	if !ok {
		return s.hookCutOff(ctx, j)
	}
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	o, err := hook.ReadOutcome(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.WarnContext(ctx, "sched: hook result file unreadable, the hook counts as cut off", "err", err)
		}
		return s.hookCutOff(ctx, j)
	}
	id, err := s.runningHold(ctx, j)
	if err != nil {
		return err
	}
	if id == "" {
		return s.mergeDone(ctx, j, MergedDetail+j.ref())
	}
	kind, stopped := hookHold(j.p)
	err = hook.Record(ctx, s.d.Store, hook.Request{Project: j.p.Name, Task: j.run.TaskID, PR: j.pr,
		Command: j.p.PostMergeHook, Dir: s.d.StateDir, Hold: kind}, id, o, nil)
	var failed *hook.FailedError
	switch {
	case errors.As(err, &failed):
		detail := hookFailedDetail(j, "post-merge hook failed: "+failed.LastLine, stopped, id)
		s.note(ctx, log, j.run, notify.Note{Project: j.p.Name, TaskID: j.run.TaskID, Text: detail})
		return s.mergeDone(ctx, j, detail)
	case err != nil:
		return fmt.Errorf("record the hook result of %s: %w", j.ref(), err)
	}
	log.InfoContext(ctx, "sched: hook result applied after a restart", "pr", j.pr, "exit_code", o.ExitCode)
	return s.mergeDone(ctx, j, MergedDetail+j.ref())
}

// runningHold is the id of the running hold of j's hook; "" when the owner lifted it.
func (s *Scheduler) runningHold(ctx context.Context, j mergeJob) (string, error) {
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
func (s *Scheduler) hookCutOff(ctx context.Context, j mergeJob) error {
	id, err := s.runningHold(ctx, j)
	if err != nil {
		return err
	}
	if id == "" {
		return s.mergeDone(ctx, j, MergedDetail+j.ref())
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
	s.note(ctx, s.logFor(j.p.Name, j.run.TaskID, j.run.ID), j.run, notify.Note{Project: j.p.Name,
		TaskID: j.run.TaskID, Text: detail})
	return s.mergeDone(ctx, j, detail)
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
	return s.afterMerge(ctx, j, fixFor), true
}
