package sched

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// startNow expedites task id with the owner's start now.
func (h *harness) startNow(id model.TaskID) {
	h.t.Helper()
	if _, err := owner.New(h.st, noDeliver{}, nil).ExpediteMatched(h.t.Context(), id, expediteWhy,
		model.ExpediteOpts{Now: true}); err != nil {
		h.t.Fatal(err)
	}
}

// see SCENARIOS CH-63
func TestExpediteStartNow(t *testing.T) {
	parallel(t)
	t.Run("CH-63_start_now_dispatches_before_a_higher_priority_queued_task", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel = 1
		h := newHarness(t, cfg)
		high := ownerTask("h1")
		high.Priority = model.PriorityHigh
		h.addTask(high)
		h.addTask(ownerTask("a2"))
		h.startNow("a2")
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.quiet()
		starts := h.rt.starts()
		if len(starts) == 0 || starts[0].TaskID != "a2" {
			t.Fatalf("first start = %v, want a2 ahead of the high task h1", starts)
		}
		if now, err := h.st.StartNowTasks(h.t.Context(), projAlpha); err != nil || now["a2"] {
			t.Error("a2 keeps start now after it started, want it cleared")
		}
	})

	t.Run("CH-63_start_now_passes_a_serial_holder_a_full_lane_and_full_slots", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].MaxParallel, cfg.Projects[0].FixLaneSlots, cfg.Projects[0].Serial = 1, 1, true
		h := newHarness(t, cfg)
		h.seedOpenPRAt("a1", model.TaskGating, 0)
		h.laneTask("f1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.expedite("a2")
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Fatalf("a2 runs = %d, want none: an expedite without start now waits for the full lane", len(runs))
		}
		h.startNow("a2")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-63_a_stop_hold_still_stops_start_now", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.addTask(ownerTask("a2"))
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: "stop"})
			return err
		})
		h.startNow("a2")
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none under a stop hold", len(runs))
		}
	})

	t.Run("CH-63_a_paused_project_starts_a_start_now_task_beside_a_running_lane_task", func(t *testing.T) {
		h := pausedWithLane(t)
		h.startNow("f2")
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.stillStopped()
	})
}
