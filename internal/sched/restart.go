package sched

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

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
	ids := map[model.TaskID]bool{}
	for id := range s.gates {
		ids[id] = true
	}
	for _, m := range []map[model.TaskID]bool{s.checking, s.goAgain, s.merging} {
		for id := range m {
			ids[id] = true
		}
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
	for id := range s.saved {
		ids[id] = true
	}
	var set []store.LoopState
	var drop []model.TaskID
	for id := range ids {
		l, err := s.loopState(id)
		if err != nil {
			return err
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
	if len(set) == 0 && len(drop) == 0 {
		return nil
	}
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, l := range set {
			if err := tx.SetLoopState(ctx, l); err != nil {
				return err
			}
		}
		for _, id := range drop {
			if err := tx.DropLoopState(ctx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: write the loop states: %w", err)
	}
	for _, l := range set {
		s.saved[l.TaskID] = l
	}
	for _, id := range drop {
		delete(s.saved, id)
	}
	return nil
}

// loopState is what the loop keeps of task id now.
func (s *Scheduler) loopState(id model.TaskID) (store.LoopState, error) {
	l := store.LoopState{TaskID: id, ReviewHead: s.reviewed[id], Held: s.held[id].heldWhy, GoStands: s.goAgain[id],
		Merging: s.merging[id], ReadyHead: s.readyHead[id], GoHead: s.goHead[id]}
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
	case s.checking[id]:
		l.Phase = loopChecking
	}
	return l, nil
}

func sameLoop(a, b store.LoopState) bool {
	return bytes.Equal(a.Gate, b.Gate) && a.Phase == b.Phase && a.ReviewHead == b.ReviewHead && a.Held == b.Held &&
		a.GoStands == b.GoStands && a.Merging == b.Merging && a.ReadyHead == b.ReadyHead && a.GoHead == b.GoHead
}

func emptyLoop(l store.LoopState) bool {
	return sameLoop(l, store.LoopState{})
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
	n := len(runs)
	if n == 0 || runs[n-1].Result == nil || runs[n-1].Result.Kind != model.ResultDonePR {
		return mergeJob{}, false, nil
	}
	run := runs[n-1]
	return mergeJob{p: p, run: run, pr: run.Result.PR, shape: t.Shape, regate: true}, true, nil
}

// resumeGating starts again the merge, the held merge or the gate read a stop cut off.
func (s *Scheduler) resumeGating(ctx context.Context, p config.Project, t model.Task, l store.LoopState,
	armed []store.Timer) error {
	j, ok, err := s.lastPR(ctx, p, t)
	if err != nil || !ok {
		return err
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
		if unread, err := s.readCutOff(ctx, t.ID); err != nil || unread && !gateArmed(t.ID, armed) {
			if err != nil {
				return err
			}
			return s.gateTurn(ctx, p, j.run, j.pr)
		}
		return s.goWhileDown(ctx, p, t)
	}
	return nil
}

// readCutOff reports whether task id's gate was never read since its latest result or retry: a stop cut off
// the first read before the loop stored its phase.
func (s *Scheduler) readCutOff(ctx context.Context, id model.TaskID) (bool, error) {
	evs, err := s.d.Store.Events(ctx, id)
	if err != nil {
		return false, fmt.Errorf("read the events: %w", err)
	}
	var asked, read int64
	for _, ev := range evs {
		switch ev.Type {
		case model.EventResultReported, model.EventGateRetried:
			asked = ev.Seq
		case model.EventGateVerdict:
			read = ev.Seq
		}
	}
	return asked > read, nil
}

// resumeResult takes the latest run's result again when a stop kept the loop from taking it: reported while
// fanind was down, or its handling cut off before the task left running (SCENARIOS SP-18).
func (s *Scheduler) resumeResult(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the runs: %w", err)
	}
	if len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	if run.Result == nil || run.State.Terminal() {
		return nil
	}
	if run.State != model.RunReported {
		evs, err := s.d.Store.Events(ctx, t.ID)
		if err != nil {
			return fmt.Errorf("read the events: %w", err)
		}
		var result, state int64
		for _, ev := range evs {
			switch {
			case ev.RunID != run.ID:
			case ev.Type == model.EventResultReported:
				result = ev.Seq
			case ev.Type == model.EventRunState:
				state = ev.Seq
			}
		}
		if result <= state {
			return nil
		}
	}
	return s.onStoreEvent(ctx, model.Event{Type: model.EventResultReported, Project: p.Name, TaskID: t.ID,
		RunID: run.ID})
}

// goWhileDown applies a go the owner gave after the task's last gate verdict while no loop read it (SCENARIOS
// SP-18, MG-12): the loop's cursor starts at the last event.
func (s *Scheduler) goWhileDown(ctx context.Context, p config.Project, t model.Task) error {
	evs, err := s.d.Store.Events(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	var goSeq, verdictSeq int64
	for _, ev := range evs {
		switch ev.Type {
		case model.EventOwnerGo:
			goSeq = ev.Seq
		case model.EventGateVerdict:
			verdictSeq = ev.Seq
		}
	}
	if goSeq <= verdictSeq {
		return nil
	}
	return s.ownerGo(ctx, p, t.ID)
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
		return s.hookCutOff(ctx, j)
	case p.PostMergeHook == "":
		return s.mergeDone(ctx, j, merged)
	}
	if err := s.releaseStale(ctx, p, t.ID); err != nil {
		return err
	}
	j.resume = resumeHook
	return s.beginMerge(ctx, j)
}

// hookCutOff records the hook a stop cut off as failed and tells the owner; its running hold and the stale lock
// stay (SCENARIOS MG-5). A hold the owner lifted meanwhile ends the task merged.
func (s *Scheduler) hookCutOff(ctx context.Context, j mergeJob) error {
	holds, err := s.d.Store.Holds(ctx, j.p.Name)
	if err != nil {
		return fmt.Errorf("read the holds of %s: %w", j.p.Name, err)
	}
	var id string
	for _, h := range holds {
		if h.Reason == hook.RunningReason(j.pr) {
			id = h.ID
		}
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
