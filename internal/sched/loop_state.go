package sched

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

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
	if isOffLoop(ctx) {
		return fmt.Errorf("%w: write the loop state from a background goroutine; use Store.Transition there", ErrOffLoop)
	}
	cursors := s.cursorChanges()
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if fn != nil {
			if err := fn(ctx, tx); err != nil {
				return err
			}
		}
		return writeLoop(ctx, tx, cursors, set, drop)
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

// writeLoop writes the moved event cursors, sets set and drops drop in tx.
func writeLoop(ctx context.Context, tx *store.Tx, cursors map[string]int64, set []store.LoopState,
	drop []model.TaskID) error {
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
	for id := range s.asides {
		ids[id] = true
	}
	for id := range s.busy {
		ids[id] = true
	}
	for _, m := range []map[model.TaskID]string{s.reviewed, s.readyHead, s.askedHead, s.goHead, s.heads.gated} {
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
		AskedHead: s.askedHead[id], GatedHead: s.heads.gated[id],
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
	case s.busy[id] != turnIdle || s.asides[id] != 0:
		l.Phase = loopReading
	case s.inFlight(id, model.LeasePreGo) || s.waiting(id, model.LeasePreGo):
		l.Phase = loopChecking
	}
	return l, nil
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
	if l.AskedHead != "" {
		s.askedHead[id] = l.AskedHead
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
