package sched

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// SlotRepoll is how long a gate return waits before its gate is read again while no slot is free (SCENARIOS CH-10).
const SlotRepoll = 30 * time.Second

// slotWaitDetail is the detail of a slot_wait_started event.
const slotWaitDetail = "ready task skipped: no slot (gate return waits for a slot)"

// slotWaitEvent is what a waiting gate return waits for, for the skip log WD-13 and WD-14 read.
const slotWaitEvent = "a slot frees"

// slotWait is a gate return that waits for a free slot; woken is set once its gate poll was armed for a freed one.
type slotWait struct {
	woken bool
}

// returnMax is the slots task id may use for a gate return: max_parallel and return_slots, plus the fix lane's slots.
func (s *Admission) returnMax(ctx context.Context, p config.Project, id model.TaskID) (int, error) {
	fixes, err := s.fixLane(ctx, p)
	if err != nil {
		return 0, err
	}
	max := p.MaxParallel + p.ReturnSlots
	if fixes[id] {
		max += laneSlots(p)
	}
	return max, nil
}

// awaitSlot reports whether the gate return of run waits: a return from gating to running needs a free slot like
// any start (SCENARIOS CH-10). A waiting task stays in gating, keeps a slot reserved against queued new work and has
// its gate read again.
func (s *Admission) awaitSlot(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	if held, err := s.host.drainHolds(ctx, p, run); held || err != nil {
		return held, err
	}
	max, err := s.returnMax(ctx, p, run.TaskID)
	if err != nil {
		return false, err
	}
	l, err := s.load(ctx, p)
	if err != nil {
		return false, err
	}
	if l.slots < max {
		delete(s.host.slotWaiting(), run.TaskID)
		return false, nil
	}
	if _, waits := s.host.slotWaiting()[run.TaskID]; !waits {
		if err := s.slotWaitStarted(ctx, p, run); err != nil {
			return false, err
		}
	}
	s.host.slotWaiting()[run.TaskID] = &slotWait{}
	s.host.gateStates()[run.TaskID] = gate.State{}
	_, err = storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerPoll,
		DueAt: s.d.Clock.Now().Add(SlotRepoll)})
	if err != nil {
		return false, fmt.Errorf("sched: read the gate of %s again while it waits for a slot: %w", run.TaskID, err)
	}
	return true, nil
}

// slotWaitStarted records the start of a gate return's wait for a slot, once per wait (SCENARIOS SF-29).
func (s *Admission) slotWaitStarted(ctx context.Context, p config.Project, run model.Run) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Project: p.Name, TaskID: run.TaskID, RunID: run.ID,
			Type: model.EventSlotWaitStarted, Detail: slotWaitDetail})
		return err
	})
	if err != nil {
		return fmt.Errorf("sched: record the slot wait of %s: %w", run.TaskID, err)
	}
	s.host.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: ready task skipped", "reason", slotWaitDetail,
		"reason_class", string(model.ReasonSelf), "event", slotWaitEvent, "live", true)
	return nil
}

// reserveReturns counts the gate returns of p that wait for a slot into l.reserved, so no queued task takes the slot
// a return will use, and arms the gate poll of a waiting one at once when a slot is free for it.
func (s *Admission) reserveReturns(ctx context.Context, p config.Project, l *load) error {
	ids := make([]model.TaskID, 0, len(s.host.slotWaiting()))
	for id := range s.host.slotWaiting() {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		t, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return fmt.Errorf("sched: read task %s: %w", id, err)
		}
		if t.Project != p.Name {
			continue
		}
		if t.State != model.TaskGating {
			delete(s.host.slotWaiting(), id)
			continue
		}
		l.reserved++
		w := s.host.slotWaiting()[id]
		max, err := s.returnMax(ctx, p, id)
		if err != nil {
			return err
		}
		if w.woken || l.slots+l.reserved > max {
			continue
		}
		w.woken = true
		_, err = storeTimers{s.d.Store}.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: id, Kind: gate.TimerPoll,
			DueAt: s.d.Clock.Now()})
		if err != nil {
			return fmt.Errorf("sched: wake the gate return of %s: %w", id, err)
		}
	}
	return nil
}
