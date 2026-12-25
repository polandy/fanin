package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	parallel(t)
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
}

// ownerIn seeds id as a needs_owner holder with an open PR in lane.
func (h *harness) ownerIn(id model.TaskID, lane string) {
	h.t.Helper()
	h.parkedIn(id, model.TaskNeedsOwner, lane)
}

// parkedIn seeds id as a holder in state with an open PR in lane.
func (h *harness) parkedIn(id model.TaskID, state model.TaskState, lane string) {
	h.t.Helper()
	h.seedOpenPR(id, state)
	h.sql(fmt.Sprintf(`UPDATE tasks SET lane = '%s' WHERE id = '%s'`, lane, id))
}

// gateVerdict stores a gate verdict of id in state.
func (h *harness) gateVerdict(id model.TaskID, state model.Verdict) {
	h.t.Helper()
	detail, attrs, err := model.GateVerdict{State: state, PR: heldPR, Summary: "ci " + string(state)}.Record()
	if err != nil {
		h.t.Fatal(err)
	}
	h.taskEvent(model.Event{Type: model.EventGateVerdict, TaskID: id, Detail: detail, Attrs: attrs})
}

// taskEvent appends ev in project alpha.
func (h *harness) taskEvent(ev model.Event) {
	h.t.Helper()
	ev.Project = projAlpha
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, ev)
		return err
	})
}

// resume queues parked task id again, as an owner answer does.
func (h *harness) resume(id model.TaskID) {
	h.t.Helper()
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, id, model.TaskQueued, "answered"); err != nil {
			return err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: projAlpha, TaskID: id})
		return err
	})
}

// mustStart waits until id's first run works; it fails at once when two full steps left the ready task queued.
func (h *harness) mustStart(id model.TaskID) {
	h.t.Helper()
	h.quiet()
	h.quiet()
	if len(h.events(id, model.EventRunStarted)) == 0 {
		h.t.Fatalf("run %s did not start: %s is %s, want it started in its freed lane", RunID(id, 1), id, h.task(id).State)
	}
	h.until(h.runIn(RunID(id, 1), model.RunWorking))
}

// assertLaneHeld checks that ui task a2 waits on its lane while backend task a3, the positive signal, starts.
func (h *harness) assertLaneHeld() {
	h.t.Helper()
	h.addTask(inLane("a2", "ui"))
	if got, want := h.queueWait("a2"), "lane ui busy"; got != want {
		h.t.Errorf("a2 queue wait = %q, want %q", got, want)
	}
	h.addTask(inLane("a3", "backend"))
	h.until(h.runIn(RunID("a3", 1), model.RunWorking))
	h.assertQueued("a2")
}

// see SCENARIOS CH-77
func TestSerialLanesParkOwnerWait(t *testing.T) {
	parallel(t)
	t.Run("CH-77_the_next_task_of_the_lane_starts_while_the_holder_waits_on_the_owner", func(t *testing.T) {
		h := lanesHarness(t)
		h.ownerIn("a1", "ui")
		h.start()
		h.addTask(inLane("a2", "ui"))
		h.mustStart("a2")
	})

	for _, state := range []model.TaskState{model.TaskNeedsOwner, model.TaskPaused} {
		t.Run("CH-77_a_resumed_"+string(state)+"_holder_starts_next_after_the_lanes_running_task", func(t *testing.T) {
			h := lanesHarness(t)
			h.parkedIn("a1", state, "ui")
			h.start()
			h.addTask(inLane("a2", "ui"))
			h.mustStart("a2")
			h.addTask(highTask(inLane("a3", "ui")))
			h.resume("a1")
			h.quiet()
			h.quiet()
			if got := h.task("a1").State; got != model.TaskQueued {
				t.Fatalf("a1 state = %s, want %s while %s runs", got, model.TaskQueued, RunID("a2", 1))
			}
			if got, want := h.queueWait("a1"), "lane ui busy"; got != want {
				t.Errorf("a1 queue wait = %q, want %q", got, want)
			}
			h.merge("a2")
			h.until(h.runIn(RunID("a1", 2), model.RunWorking))
			h.assertQueued("a3")
		})
	}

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
		h.gateVerdict("a1", model.VerdictGreen)
		h.start()
		h.addTask(inLane("a2", "ui"))
		if got, want := h.queueWait("a2"), "lane ui busy"; got != want {
			t.Errorf("a2 queue wait = %q, want %q", got, want)
		}
		h.assertQueued("a2")
	})
}

// see SCENARIOS CH-77
func TestSerialLanesParkPaused(t *testing.T) {
	parallel(t)
	t.Run("CH-77_the_next_task_of_the_lane_starts_while_the_holder_is_paused_on_the_owner", func(t *testing.T) {
		h := lanesHarness(t)
		h.parkedIn("a1", model.TaskPaused, "ui")
		h.gateVerdict("a1", model.VerdictRed)
		h.start()
		h.addTask(inLane("a2", "ui"))
		h.mustStart("a2")
		if got := h.task("a1"); got.State != model.TaskPaused {
			t.Errorf("a1 state = %s, want it still %s", got.State, model.TaskPaused)
		}
	})

	t.Run("CH-77_above_max_parked_prs_a_paused_holder_keeps_its_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.parkedIn("a1", model.TaskPaused, "ui")
		h.parkedIn("b1", model.TaskPaused, "ui")
		h.ownerIn("b2", "ui")
		h.start()
		h.assertLaneHeld()
	})

	t.Run("CH-77_a_retryable_pause_keeps_the_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.parkedIn("a1", model.TaskGating, "ui")
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskStateCause(ctx, "a1", model.TaskPaused, model.StopTransient, "forge unreachable")
		})
		h.start()
		h.assertLaneHeld()
	})

	for name, key := range map[string]string{"fix": redTest, "hold": HoldCheckKey + "lint"} {
		t.Run("CH-77_a_pause_that_waits_on_a_"+name+"_keeps_the_lane", func(t *testing.T) {
			h := lanesHarness(t)
			h.parkedIn("a1", model.TaskPaused, "ui")
			h.tx(func(ctx context.Context, tx *store.Tx) error { return tx.AddSuspectWait(ctx, projAlpha, key, "a1") })
			h.start()
			h.assertLaneHeld()
		})
	}

	t.Run("CH-77_a_paused_holder_whose_gate_is_green_keeps_the_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.parkedIn("a1", model.TaskPaused, "ui")
		h.gateVerdict("a1", model.VerdictGreen)
		h.start()
		h.assertLaneHeld()
	})

	t.Run("CH-77_an_unreadable_verdict_is_an_error_and_keeps_the_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.parkedIn("a1", model.TaskPaused, "ui")
		h.taskEvent(model.Event{Type: model.EventGateVerdict, TaskID: "a1", Detail: "garbage"})
		h.addTask(inLane("a2", "ui"))
		h.start()
		var err error
		h.onLoop(func(ctx context.Context) { _, err = h.s.openPRs(ctx, h.alpha()) })
		if !errors.Is(err, model.ErrMalformedVerdict) || !strings.Contains(err.Error(), "a1") {
			t.Fatalf("open PRs error = %v, want %v naming a1", err, model.ErrMalformedVerdict)
		}
		h.until(h.logged(stepFailed))
		if got := h.task("a2").State; got != model.TaskQueued {
			t.Errorf("a2 state = %s, want %s: the lane stays held", got, model.TaskQueued)
		}
	})

	t.Run("CH-77_a_strictly_serial_project_keeps_a_paused_holder", func(t *testing.T) {
		h := newHarness(t, serialTwoSlots())
		h.parkedIn("a1", model.TaskPaused, "ui")
		h.start()
		h.addTask(inLane("a2", "ui"))
		if got := h.queueWait("a2"); got == "" {
			t.Errorf("a2 queue wait is empty, want the serial wait")
		}
		h.assertQueued("a2")
	})
}

// givenUpIn seeds id as a holder of lane with a green gate whose merge fanind gave up.
func (h *harness) givenUpIn(id model.TaskID, lane string) {
	h.t.Helper()
	h.gatingIn(id, lane)
	h.gateVerdict(id, model.VerdictGreen)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskStateAttrs(ctx, id, model.TaskNeedsOwner, "merge given up",
			model.Attrs{model.AttrMergeGivenUp: model.AttrTrue})
	})
}

// see SCENARIOS CH-77
func TestSerialLanesGivenUpMerge(t *testing.T) {
	parallel(t)
	t.Run("CH-77_a_given_up_merge_frees_the_lane_and_the_answered_holder_is_next_in_it", func(t *testing.T) {
		h := lanesHarness(t)
		h.givenUpIn("a1", "ui")
		h.start()
		h.addTask(inLane("a2", "ui"))
		h.mustStart("a2")
		h.addTask(highTask(inLane("a3", "ui")))
		h.resume("a1")
		if got, want := h.queueWait("a1"), "lane ui busy"; got != want {
			t.Errorf("a1 queue wait = %q, want %q", got, want)
		}
		h.merge("a2")
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.assertQueued("a3")
	})

	t.Run("CH-77_a_holder_that_waits_for_the_go_on_a_green_head_keeps_the_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.gatingIn("a1", "ui")
		h.gateVerdict("a1", model.VerdictGreen)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskNeedsOwner, "waits for the go")
		})
		h.start()
		h.assertLaneHeld()
		var adm model.Admission
		var err error
		h.onLoop(func(ctx context.Context) { adm, err = h.s.admit(ctx, h.alpha(), h.task("a2")) })
		if err != nil {
			t.Fatal(err)
		}
		if adm.Admit || adm.Wait.Task != "a1" {
			t.Errorf("admission of a2 = %+v, want it to wait on a1", adm)
		}
	})

	t.Run("CH-77_unreadable_attrs_are_an_error_and_keep_the_lane", func(t *testing.T) {
		h := lanesHarness(t)
		h.givenUpIn("a1", "ui")
		h.unchecked.Store(true)
		h.start()
		h.quiet()
		h.sql(`UPDATE events SET attrs = '{"merge_given_up":"maybe"}' WHERE task_id = 'a1' AND attrs LIKE '%merge_given_up%'`)
		h.addTask(inLane("a2", "ui"))
		var err error
		h.onLoop(func(ctx context.Context) { _, err = h.s.openPRs(ctx, h.alpha()) })
		if !errors.Is(err, model.ErrInvalidAttrs) {
			t.Fatalf("open PRs error = %v, want %v", err, model.ErrInvalidAttrs)
		}
		h.until(h.logged(stepFailed))
		if got := h.task("a2").State; got != model.TaskQueued {
			t.Errorf("a2 state = %s, want %s: the lane stays held", got, model.TaskQueued)
		}
	})
}

// gatingIn seeds id as a gating holder with an open PR in lane.
func (h *harness) gatingIn(id model.TaskID, lane string) {
	h.t.Helper()
	h.parkedIn(id, model.TaskGating, lane)
}

// see SCENARIOS CH-69
func TestSerialLanesCountPerLane(t *testing.T) {
	parallel(t)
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
