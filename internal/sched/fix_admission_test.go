package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fixOf adds lane task id as the fix of target, as fanin task add --fix-for does.
func (h *harness) fixOf(id, target model.TaskID) {
	h.t.Helper()
	h.laneTask(id)
	key := "fix-for:" + string(target)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: key, TaskID: target, FixTask: id})
		if err != nil {
			return err
		}
		return tx.AddSuspectWait(ctx, projAlpha, key, target)
	})
}

// see SCENARIOS CH-55, CH-56
func TestFixOfRunningLaneTask(t *testing.T) {
	parallel(t)
	t.Run("CH-55_a_fix_of_a_running_lane_task_starts_with_the_lane_full", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.withOwner()
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.fixOf("g1", "f1")
		h.until(h.runIn(RunID("g1", 1), model.RunWorking))
		h.quiet()
		if n := len(h.stallQuestions()); n != 0 {
			t.Errorf("questions = %d, want none for a fix one level deep", n)
		}
	})

	t.Run("CH-56_a_fix_of_that_fix_does_not_start_and_raises_one_question", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.withOwner()
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.fixOf("g1", "f1")
		h.until(h.runIn(RunID("g1", 1), model.RunWorking))
		h.fixOf("g2", "g1")
		h.until(func() bool { return len(h.stallQuestions()) == 1 })
		h.quiet()
		if runs := h.runs("g2"); len(runs) != 0 {
			t.Errorf("g2 runs = %d, want none: a fix of a fix is refused", len(runs))
		}
		qs := h.stallQuestions()
		if len(qs) != 1 || !strings.Contains(qs[0].Question, string(model.FixBlockDepth)) {
			t.Errorf("questions = %+v, want one naming depth", qs)
		}
		evs := h.eventsOf("g2", model.EventFixBlocked)
		if len(evs) != 1 || evs[0].Attrs[model.AttrReason] != string(model.FixBlockDepth) {
			t.Errorf("fix_blocked events = %+v, want one depth", evs)
		}
	})

	t.Run("CH-55_without_fix_for_the_lane_limit_holds", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.withOwner()
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.laneTask("f3")
		h.quiet()
		if runs := h.runs("f3"); len(runs) != 0 {
			t.Fatalf("f3 runs = %d, want none while f1 and f2 hold both lane slots", len(runs))
		}
		h.cancelTask("f1")
		h.until(h.runIn(RunID("f3", 1), model.RunWorking))
	})

	t.Run("CH-56_an_unreadable_fix_link_is_an_error_never_a_free_lane", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.start()
		restore := h.renamed("suspect_waits")
		h.laneTask("g1")
		var err error
		h.onLoop(func(ctx context.Context) { _, _, err = h.s.livenessInput(ctx, h.alpha()) })
		restore()
		if err == nil {
			t.Error("livenessInput = nil, want the read error of the fix links")
		}
	})
}
