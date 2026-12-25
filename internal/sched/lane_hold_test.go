package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// seedLanePR stores lane task id in state with one ended run that reported PR heldPR.
func (h *harness) seedLanePR(id model.TaskID, state model.TaskState) {
	h.t.Helper()
	task := ownerTask(id)
	task.FixLane = true
	h.addTask(task)
	run := RunID(id, 1)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: 1, Branch: heldBranch, Token: "t",
			Worker: model.Worker{Agent: AgentName(id, 1)}}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: heldPR, Branch: heldBranch})
	})
	h.sql(`UPDATE tasks SET state = '` + string(state) + `' WHERE id = '` + string(id) + `'`)
	h.sql(`UPDATE runs SET state = 'succeeded' WHERE task_id = '` + string(id) + `'`)
}

// laneSkip returns why ready task id waits, as the liveness check says it.
func (h *harness) laneSkip(id model.TaskID) (sk model.Skip, found bool) {
	h.t.Helper()
	h.onLoop(func(ctx context.Context) {
		in, _, err := h.s.livenessInput(ctx, h.alpha())
		if err != nil {
			h.t.Errorf("livenessInput = %v", err)
			return
		}
		for _, s := range model.Evaluate(in).Skips {
			if s.Task == id {
				sk, found = s, true
			}
		}
	})
	return sk, found
}

func TestFixLaneHold(t *testing.T) {
	parallel(t)
	t.Run("CH-26_lane_tasks_gating_behind_a_ci_hold_take_no_slot_and_the_hold_fix_starts", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.seedLanePR("l1", model.TaskGating)
		h.seedLanePR("l2", model.TaskGating)
		h.addTask(ownerTask("f9"))
		h.setHold(model.HoldCI, "f9")
		h.start()
		h.until(h.runIn(RunID("f9", 1), model.RunWorking))
		if n := len(h.rt.starts()); n != 1 {
			t.Errorf("starts = %d, want the hold's fix task only", n)
		}
	})

	t.Run("CH-27_a_third_lane_task_waits_and_its_reason_names_both_holders", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.laneTask("f1")
		h.laneTask("f2")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.laneTask("f3")
		h.quiet()
		if n := len(h.rt.starts()); n != 2 {
			t.Errorf("starts = %d, want 2: the lane is full", n)
		}
		sk, ok := h.laneSkip("f3")
		if !ok || sk.Kind != model.SkipFixLane || !strings.Contains(sk.Detail, "f1") || !strings.Contains(sk.Detail, "f2") {
			t.Errorf("skip of f3 = %+v, %v; want a fix lane skip naming f1 and f2", sk, ok)
		}
		w, _ := model.WaitingOf(h.task("f3"), model.WaitInput{Skips: map[model.TaskID]model.Skip{"f3": sk}})
		if w.Kind != model.WaitFixLane || w.Text != sk.Detail {
			t.Errorf("waiting = %+v, want the fix lane kind with the skip's detail", w)
		}
	})

	t.Run("CH-28_the_extra_physical_slot_is_given_to_the_hold_fix_once", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.addTask(ownerTask("o1"))
		h.start()
		h.until(h.runIn(RunID("o1", 1), model.RunWorking))
		h.laneTask("f1")
		h.laneTask("f2")
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.until(h.runIn(RunID("f2", 1), model.RunWorking))
		h.addTask(ownerTask("f9"))
		h.setHold(model.HoldCI, "f9")
		h.laneTask("f5")
		h.until(h.runIn(RunID("f9", 1), model.RunWorking))
		h.quiet()
		if runs := h.runs("f5"); len(runs) != 0 {
			t.Errorf("f5 runs = %d, want none: the extra slot is the hold fix's alone", len(runs))
		}
		if n := len(h.rt.starts()); n != 4 {
			t.Errorf("starts = %d, want 4: three slots and the hold fix", n)
		}
	})

	t.Run("CH-29_unreadable_holds_start_nothing_and_are_an_error", func(t *testing.T) {
		h := newHarness(t, laneConfig())
		h.start()
		restore := h.renamed("holds")
		h.laneTask("f3")
		var err, busyErr error
		h.onLoop(func(ctx context.Context) {
			err = h.s.fill(ctx, h.alpha())
			_, busyErr = h.s.fixLaneBusy(ctx, h.alpha(), map[model.TaskID]bool{"f3": true}, "f3")
		})
		restore()
		if err == nil || busyErr == nil || !strings.Contains(busyErr.Error(), "holds") {
			t.Errorf("fill = %v, fixLaneBusy = %v; want read errors", err, busyErr)
		}
		if n := len(h.rt.starts()); n != 0 {
			t.Errorf("starts = %d, want none", n)
		}
	})
}
