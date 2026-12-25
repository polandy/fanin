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
	parallel(t)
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
		h.addTask(ownerTask("t4"))
		h.addTask(ownerTask("t3"))
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.expedite("t3")
		h.expedite("t4")
		h.quiet()
		if n := len(h.runs("t3")) + len(h.runs("t4")); n != 0 {
			t.Fatalf("expedited runs = %d, want none while the lane is full", n)
		}
		h.cancelTask("f1")
		h.until(h.runIn(RunID("t3", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("t4"); len(runs) != 0 {
			t.Errorf("t4 runs = %d, want none: t3 was expedited first", len(runs))
		}
	})

	t.Run("OA-55_a_moved_lane_task_is_admitted_next", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.addTask(ownerTask("t3"))
		h.addTask(ownerTask("t4"))
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.expedite("t3")
		h.expedite("t4")
		h.quiet()
		if err := owner.New(h.st, noDeliver{}, nil).MoveTask(h.t.Context(), "t4", model.PlaceBefore, "t3"); err != nil {
			t.Fatal(err)
		}
		h.cancelTask("f1")
		h.until(func() bool { return len(h.runs("t3"))+len(h.runs("t4")) > 0 })
		h.quiet()
		if t3, t4 := len(h.runs("t3")), len(h.runs("t4")); t3 != 0 || t4 != 1 {
			t.Fatalf("runs: t3 = %d, t4 = %d, want only t4, which was moved before t3", t3, t4)
		}
		h.until(h.runIn(RunID("t4", 1), model.RunWorking))
	})

	t.Run("CH-22_the_lane_order_survives_a_restart", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.addTask(ownerTask("t4"))
		h.addTask(ownerTask("t3"))
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.expedite("t3")
		h.expedite("t4")
		h.quiet()
		h.restart()
		h.cancelTask("f1")
		h.until(h.runIn(RunID("t3", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("t4"); len(runs) != 0 {
			t.Errorf("t4 runs = %d, want none: t3 holds the free slot", len(runs))
		}
	})
}

func TestLaneFull(t *testing.T) {
	tests := []struct {
		name    string
		holders []model.TaskID
		except  model.TaskID
		want    bool
	}{
		{"CH-22_two_holders_fill_two_slots", []model.TaskID{"f1", "f2"}, "t3", true},
		{"CH-22_a_holder_does_not_count_against_itself", []model.TaskID{"f1", "f2"}, "f2", false},
		{"CH-22_one_holder_leaves_a_slot", []model.TaskID{"f2"}, "t3", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := laneFull(tt.holders, tt.except, 2); got != tt.want {
				t.Errorf("laneFull(%v, %s, 2) = %v, want %v", tt.holders, tt.except, got, tt.want)
			}
		})
	}
}
