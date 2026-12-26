package sched

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// oneLaneSlot is laneConfig with fix_lane_slots 1, as the fix lane of the stall seen on 2026-12-21.
func oneLaneSlot() config.Config {
	cfg := laneConfig()
	cfg.Projects[0].FixLaneSlots = 1
	return cfg
}

// invariantEvents is the sched_invariant_violated events on task id of the given kind.
func (h *harness) invariantEvents(id model.TaskID, kind model.InvariantKind) []model.Event {
	h.t.Helper()
	var out []model.Event
	for _, ev := range h.eventsOf(id, model.EventSchedInvariantViolated) {
		if ev.Attrs[model.AttrKind] == string(kind) {
			out = append(out, ev)
		}
	}
	return out
}

// invariantNotes counts the notes that name a scheduler invariant violation.
func (h *harness) invariantNotes() int {
	n := 0
	for _, note := range h.nt.sent() {
		if strings.Contains(note.Text, InvariantNotePrefix) {
			n++
		}
	}
	return n
}

// see SCENARIOS FX-4
func TestLaneSlotResume(t *testing.T) {
	parallel(t)
	t.Run("FX-4_two_parked_fix_tasks_resumed_in_one_tick_start_exactly_one_run", func(t *testing.T) {
		h := newHarness(t, oneLaneSlot())
		h.withOwner()
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.silentStop(h.run(RunID("f1", 1)))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.silentStop(h.run(RunID("f2", 1)))
		svc := owner.New(h.st, owner.NoDeliverer{}, slog.New(slog.DiscardHandler))
		var errs []error
		h.onLoop(func(ctx context.Context) {
			errs = append(errs, svc.ResumeTask(ctx, "f1", resumeReason), svc.ResumeTask(ctx, "f2", resumeReason))
		})
		for _, err := range errs {
			if err != nil {
				t.Fatal(err)
			}
		}
		h.until(func() bool { return len(h.runs("f1"))+len(h.runs("f2")) == 3 })
		h.quiet()
		if n := len(h.runs("f1")) + len(h.runs("f2")); n != 3 {
			t.Errorf("runs of f1 and f2 = %d, want 3: one of the resumed tasks starts, the other waits", n)
		}
		if n := len(h.runs("f1")); n != 2 {
			t.Errorf("f1 runs = %d, want 2: f1 is first in lane order", n)
		}
	})
}

// see SCENARIOS FX-5
func TestStaleLaneOccupant(t *testing.T) {
	parallel(t)
	t.Run("FX-5_a_stale_occupant_is_freed_and_the_waiting_lane_task_starts", func(t *testing.T) {
		h := newHarness(t, oneLaneSlot())
		h.addTask(ownerTask("b1"))
		stale := ownerTask("f1")
		stale.FixLane, stale.After = true, []model.TaskID{"b1"}
		h.addTask(stale)
		h.laneTask("f2")
		h.sql(`INSERT INTO lane_slots (task_id, project, lane, since) VALUES ('f1', 'alpha', 'fix', 1)`)
		h.start()
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.quiet()
		if evs := h.invariantEvents("f1", model.InvariantStaleOccupant); len(evs) != 1 {
			t.Errorf("stale_occupant events of f1 = %+v, want one", evs)
		}
		if n := h.invariantNotes(); n != 1 {
			t.Errorf("invariant notes = %d, want one", n)
		}
		if n := len(h.runs("f1")); n != 0 {
			t.Errorf("f1 runs = %d, want none while it waits for b1", n)
		}
	})

	t.Run("FX-5_an_occupant_that_runs_is_no_violation", func(t *testing.T) {
		h := newHarness(t, oneLaneSlot())
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.quiet()
		if n := len(h.runs("f2")); n != 0 {
			t.Errorf("f2 runs = %d, want none while f1 holds the only lane slot", n)
		}
		if evs := h.invariantEvents("f1", model.InvariantStaleOccupant); len(evs) != 0 {
			t.Errorf("stale_occupant events = %+v, want none for a running occupant", evs)
		}
	})
}

// see SCENARIOS FX-6
func TestWaitCycle(t *testing.T) {
	parallel(t)
	t.Run("FX-6_an_after_cycle_is_recorded_and_noted_once", func(t *testing.T) {
		h := newHarness(t, testConfig())
		c1, c2 := ownerTask("c1"), ownerTask("c2")
		c1.After, c2.After = []model.TaskID{"c2"}, []model.TaskID{"c1"}
		h.addTask(c1)
		h.addTask(c2)
		h.start()
		h.until(func() bool { return len(h.invariantEvents("c1", model.InvariantWaitCycle)) > 0 })
		h.advance(time.Minute)
		evs := h.invariantEvents("c1", model.InvariantWaitCycle)
		if len(evs) != 1 || !strings.Contains(evs[0].Detail, "c1 -> c2 -> c1") {
			t.Errorf("wait_cycle events = %+v, want one naming c1 -> c2 -> c1", evs)
		}
		if n := h.invariantNotes(); n != 1 {
			t.Errorf("invariant notes = %d, want one", n)
		}
	})
}

// see SCENARIOS FX-5
func TestInvariantFaults(t *testing.T) {
	parallel(t)
	t.Run("FX-5_a_failed_slot_release_fails_the_check_and_records_nothing", func(t *testing.T) {
		h := newHarness(t, oneLaneSlot())
		h.setHold(model.HoldStop, "")
		h.addTask(ownerTask("b1"))
		stale := ownerTask("f1")
		stale.FixLane, stale.After = true, []model.TaskID{"b1"}
		h.addTask(stale)
		h.laneTask("f2")
		h.sql(`INSERT INTO lane_slots (task_id, project, lane, since) VALUES ('f1', 'alpha', 'fix', 1)`)
		h.fault("lane_slots", "DELETE")
		h.start()
		var err error
		h.onLoop(func(ctx context.Context) { _, err = h.s.checkInvariants(ctx, h.alpha()) })
		if err == nil || !strings.Contains(err.Error(), "record the invariant violation") {
			t.Errorf("checkInvariants = %v, want the record error", err)
		}
		if evs := h.invariantEvents("f1", model.InvariantStaleOccupant); len(evs) != 0 {
			t.Errorf("stale_occupant events = %+v, want none: the release rolled back", evs)
		}
	})
}
