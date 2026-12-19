package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// lanesHarness is a serial_parallel lanes project with a ui lane and the default lane backend, two slots and room
// for two active and two parked PRs, so only the lane rule can hold a task back.
func lanesHarness(t *testing.T) *harness {
	t.Helper()
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 2, 2, true
	p.SerialParallel = config.SerialParallelLanes
	p.Lanes = []config.Lane{{Name: "ui", Paths: []string{"internal/api/web/**"}}, {Name: "backend"}}
	return newHarness(t, cfg)
}

// inLane is an owner task of lane.
func inLane(id model.TaskID, lane string) model.Task {
	t := ownerTask(id)
	t.Lane = lane
	return t
}

// see SCENARIOS CH-64
func TestSerialLanesAdmit(t *testing.T) {
	t.Run("CH-64_a_backend_task_starts_beside_a_ui_holder", func(t *testing.T) {
		h := lanesHarness(t)
		h.start()
		h.addTask(inLane("a1", "ui"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(inLane("a2", "backend"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-64_a_second_ui_task_waits_until_the_ui_holder_merges", func(t *testing.T) {
		h := lanesHarness(t)
		h.start()
		h.addTask(inLane("a1", "ui"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(highTask(inLane("a2", "ui")))
		if got, want := h.queueWait("a2"), "lane ui busy"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("a2")
		h.merge("a1")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-64_a_waiting_ui_task_never_blocks_a_backend_task", func(t *testing.T) {
		h := lanesHarness(t)
		h.start()
		h.addTask(inLane("a1", "ui"))
		h.until(h.runIn(RunID("a1", 1), model.RunWorking))
		h.addTask(highTask(inLane("a2", "ui")))
		h.addTask(inLane("a3", "backend"))
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.assertQueued("a2")
	})

	t.Run("CH-64_a_parked_pr_holder_keeps_its_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.sql(`UPDATE tasks SET lane = 'ui' WHERE id = 'a1'`)
		h.start()
		h.addTask(inLane("a2", "ui"))
		if got, want := h.queueWait("a2"), "lane ui busy"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.addTask(inLane("a3", "backend"))
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.assertQueued("a2")
	})
}
