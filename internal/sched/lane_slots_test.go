package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/config"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// laneConfig is the test config with one ordinary slot and the lane's default two.
func laneConfig() (cfg config.Config) {
	cfg = testConfig()
	cfg.Projects[0].MaxParallel, cfg.Projects[0].FixLaneSlots = 1, 2
	return cfg
}

func (h *harness) laneTask(id model.TaskID) {
	h.t.Helper()
	task := ownerTask(id)
	task.FixLane = true
	h.addTask(task)
}

func (h *harness) expedite(id model.TaskID) {
	h.t.Helper()
	if err := owner.New(h.st, noDeliver{}, nil).Expedite(h.t.Context(), id, expediteWhy); err != nil {
		h.t.Fatal(err)
	}
}

func TestFixLaneSlots(t *testing.T) {
	t.Run("CH-19_a_third_lane_task_waits_and_starts_when_one_finishes", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.laneTask("f3")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("f3"); len(runs) != 0 {
			t.Fatalf("f3 runs = %d, want none while f1 and f2 hold both lane slots", len(runs))
		}
		h.cancelTask("f1")
		h.until(h.runIn(RunID("f3", 1), model.RunWorking))
	})

	t.Run("CH-19_fix_lane_slots_of_one_keeps_one_lane_task_at_a_time", func(t *testing.T) {
		cfg := laneConfig()
		cfg.Projects[0].FixLaneSlots = 1
		h := newHarness(t, cfg)
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("f2"); len(runs) != 0 {
			t.Errorf("f2 runs = %d, want none: the lane has one slot", len(runs))
		}
	})

	t.Run("CH-20_a_parked_lane_task_frees_its_slot", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.laneTask("f3")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.sqlOnLoop(`UPDATE tasks SET state = 'paused' WHERE id = 'f1'`)
		h.quiet()
		h.until(h.runIn(RunID("f3", 1), model.RunWorking))
	})

	t.Run("CH-21_expedite_with_full_slots_queues_in_lane_order", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.addTask(ownerTask("a4"))
		h.addTask(ownerTask("a3"))
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.expedite("a3")
		h.expedite("a4")
		h.quiet()
		if n := len(h.runs("a3")) + len(h.runs("a4")); n != 0 {
			t.Fatalf("expedited runs = %d, want none while the lane is full", n)
		}
		h.cancelTask("f1")
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a4"); len(runs) != 0 {
			t.Errorf("a4 runs = %d, want none: a3 was expedited first", len(runs))
		}
	})

	t.Run("CH-22_the_lane_order_survives_a_restart", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.addTask(ownerTask("a4"))
		h.addTask(ownerTask("a3"))
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.expedite("a3")
		h.expedite("a4")
		h.quiet()
		h.restart()
		h.cancelTask("f1")
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("a4"); len(runs) != 0 {
			t.Errorf("a4 runs = %d, want none: a3 holds the free slot", len(runs))
		}
	})
}
