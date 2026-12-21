package sched

import (
	"context"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// lanesHarness is a serial_parallel lanes project with a ui lane and the default lane backend, two slots and room
// for two active and two parked PRs, so only the lane rule can hold a task back.
func lanesHarness(t *testing.T) *harness {
	t.Helper()
	cfg := serialTwoSlots()
	p := &cfg.Projects[0]
	p.SerialParallel = config.SerialParallelLanes
	p.Lanes = []config.Lane{{Name: "ui", Paths: []string{"internal/api/web/**"}}, {Name: "backend"}}
	return newHarness(t, cfg)
}

// serialTwoSlots is a serial project with two slots and room for two active and two parked PRs.
func serialTwoSlots() config.Config {
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 2, 2, true
	return cfg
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

	t.Run("CH-64_a_paused_pr_holder_keeps_its_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.seedOpenPR("a1", model.TaskPaused)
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

// ownerIn seeds id as a needs_owner holder with an open PR in lane.
func (h *harness) ownerIn(id model.TaskID, lane string) {
	h.t.Helper()
	h.seedOpenPR(id, model.TaskNeedsOwner)
	h.sql(fmt.Sprintf(`UPDATE tasks SET lane = '%s' WHERE id = '%s'`, lane, id))
}

// greenVerdict stores a green gate verdict of id.
func (h *harness) greenVerdict(id model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: id,
			Detail: "green", Attrs: model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}})
		return err
	})
}

// see SCENARIOS CH-77
func TestSerialLanesParkOwnerWait(t *testing.T) {
	t.Run("CH-77_the_next_task_of_the_lane_starts_while_the_holder_waits_on_the_owner", func(t *testing.T) {
		h := lanesHarness(t)
		h.ownerIn("a1", "ui")
		h.start()
		h.addTask(inLane("a2", "ui"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-77_the_parked_holder_resumes_ahead_of_new_starts_after_the_answer", func(t *testing.T) {
		h := lanesHarness(t)
		h.ownerIn("a1", "ui")
		h.start()
		h.addTask(inLane("a2", "ui"))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		h.addTask(inLane("a3", "ui"))
		h.assertQueued("a3")
		h.sql(`UPDATE tasks SET state = 'queued' WHERE id = 'a1'`)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: projAlpha, TaskID: "a1"})
			return err
		})
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.assertQueued("a3")
		if got, want := h.queueWait("a3"), "lane ui busy"; got != want {
			t.Errorf("a3 queue wait = %q, want %q", got, want)
		}
	})

	t.Run("CH-77_at_max_parked_prs_the_holder_keeps_the_slot", func(t *testing.T) {
		h := lanesHarness(t)
		h.ownerIn("a1", "ui")
		h.ownerIn("b1", "backend")
		h.ownerIn("b2", "backend")
		h.start()
		h.addTask(inLane("a2", "ui"))
		if got, want := h.queueWait("a2"), "lane ui busy"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("a2")
	})

	t.Run("CH-77_a_strictly_serial_project_keeps_the_holder_and_queues_everything", func(t *testing.T) {
		h := newHarness(t, serialTwoSlots())
		h.ownerIn("a1", "ui")
		h.start()
		h.addTask(inLane("a2", "ui"))
		if got := h.queueWait("a2"); got == "" {
			t.Errorf("a2 queue wait is empty, want the serial wait")
		}
		h.assertQueued("a2")
	})

	t.Run("CH-77_a_holder_whose_gate_is_green_keeps_the_slot", func(t *testing.T) {
		h := lanesHarness(t)
		h.ownerIn("a1", "ui")
		h.greenVerdict("a1")
		h.start()
		h.addTask(inLane("a2", "ui"))
		if got, want := h.queueWait("a2"), "lane ui busy"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("a2")
	})
}

// gatingIn seeds id as a gating holder with an open PR in lane.
func (h *harness) gatingIn(id model.TaskID, lane string) {
	h.t.Helper()
	h.seedOpenPR(id, model.TaskGating)
	h.sql(fmt.Sprintf(`UPDATE tasks SET lane = '%s' WHERE id = '%s'`, lane, id))
}

// see SCENARIOS CH-69
func TestSerialLanesCountPerLane(t *testing.T) {
	t.Run("CH-69_a_ui_task_starts_while_max_parallel_backend_tasks_gate", func(t *testing.T) {
		h := lanesHarness(t)
		h.gatingIn("b1", "backend")
		h.gatingIn("b2", "backend")
		h.start()
		h.addTask(inLane("u1", "ui"))
		h.until(h.runIn(RunID("u1", 1), model.RunWorking))
	})

	t.Run("CH-69_a_backend_task_still_waits_on_its_gating_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.gatingIn("b1", "backend")
		h.gatingIn("b2", "backend")
		h.start()
		h.addTask(inLane("b3", "backend"))
		if got, want := h.queueWait("b3"), "lane backend busy"; got != want {
			t.Errorf("b3 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("b3")
	})

	t.Run("CH-69_without_lanes_the_ui_task_still_waits", func(t *testing.T) {
		h := newHarness(t, serialTwoSlots())
		h.gatingIn("b1", "backend")
		h.gatingIn("b2", "backend")
		h.start()
		h.addTask(inLane("u1", "ui"))
		if got := h.queueWait("u1"); got == "" {
			t.Errorf("u1 queue wait is empty, want the serial wait")
		}
		h.assertQueued("u1")
	})
}
