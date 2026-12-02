package sched

import (
	"context"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const (
	heldPR     = 7
	heldBranch = "feat/a1-open"
)

// seedOpenPR stores owner task id in state with one ended run that reported PR heldPR on heldBranch.
func (h *harness) seedOpenPR(id model.TaskID, state model.TaskState) {
	h.t.Helper()
	h.addTask(ownerTask(id))
	run := RunID(id, 1)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: id, Number: 1, Slot: 1, Branch: heldBranch, Token: "t",
			Worker: model.Worker{Agent: AgentName(id, 1)}}); err != nil {
			return err
		}
		return tx.SetRunResult(ctx, run, model.Result{Kind: model.ResultDonePR, PR: heldPR, Branch: heldBranch})
	})
	h.sql(fmt.Sprintf(`UPDATE tasks SET state = '%s' WHERE id = '%s'`, state, id))
	h.sql(fmt.Sprintf(`UPDATE runs SET state = 'succeeded' WHERE task_id = '%s'`, id))
}

func TestPileUpCap(t *testing.T) {
	for _, state := range []model.TaskState{model.TaskPaused, model.TaskNeedsOwner, model.TaskFailed,
		model.TaskGating} {
		t.Run("CH-8_a_"+string(state)+"_task_with_an_open_pr_blocks_a_new_spawn", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", state)
			h.addTask(ownerTask("a2"))
			h.start()
			h.quiet()
			if runs := h.runs("a2"); len(runs) != 0 {
				t.Errorf("a2 runs = %d, want none while a1 holds PR #%d open", len(runs), heldPR)
			}
		})
	}

	for _, state := range []model.TaskState{model.TaskDone, model.TaskCanceled} {
		t.Run("CH-8_a_"+string(state)+"_task_frees_the_cap", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", state)
			h.addTask(ownerTask("a2"))
			h.start()
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}

	t.Run("CH-8_the_task_that_holds_the_pr_resumes_and_the_next_still_waits", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskQueued)
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a1", 2), model.RunWorking))
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1 holds PR #%d open", len(runs), heldPR)
		}
	})

	for name, cont := range map[string]model.Task{"pr": {PR: heldPR}, "branch": {Branch: heldBranch}} {
		t.Run("CH-8_a_task_that_continues_the_open_pr_by_its_"+name+"_starts", func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", model.TaskPaused)
			task := ownerTask("a2")
			task.PR, task.Branch = cont.PR, cont.Branch
			h.addTask(task)
			h.start()
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}

	t.Run("CH-8_a_stack_with_after_is_let_through", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a0", model.TaskDone)
		h.seedOpenPR("a1", model.TaskPaused)
		stacked := ownerTask("a2")
		stacked.After = []model.TaskID{"a0"}
		h.addTask(stacked)
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-8_the_fix_task_of_a_ci_hold_is_let_through", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskPaused)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed, FixTask: "a2"})
			return err
		})
		h.addTask(ownerTask("a2"))
		h.start()
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-8_MG-8_a_hand_opened_ci_hold_frees_the_fix_task_while_the_pr_stays_open_and_the_cap_holds_for_others",
		func(t *testing.T) {
			h := newHarness(t, testConfig())
			h.seedOpenPR("a1", model.TaskFailed)
			fix, other := ownerTask("a2"), ownerTask("a3")
			fix.Priority = model.PriorityHigh
			h.addTask(fix)
			h.addTask(other)
			h.tx(func(ctx context.Context, tx *store.Tx) error {
				_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: mainRed,
					FixTask: "a2"})
				return err
			})
			h.start()
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
			if st := h.task("a1").State; st != model.TaskFailed {
				t.Errorf("a1 state = %s, want %s: its PR stays open", st, model.TaskFailed)
			}
			if runs := h.runs("a3"); len(runs) != 0 {
				t.Errorf("a3 runs = %d, want none while a1 holds PR #%d open", len(runs), heldPR)
			}
		})

	t.Run("CH-8_a_queued_task_with_an_open_pr_blocks_until_it_starts", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskQueued)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskAfter(ctx, "a1", []model.TaskID{"a9"})
		})
		h.addTask(ownerTask("a9"))
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'a9'`)
		h.addTask(ownerTask("a2"))
		h.start()
		h.quiet()
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while queued a1 holds PR #%d open", len(runs), heldPR)
		}
	})

	t.Run("CH-8_unreadable_runs_fail_closed", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskQueued)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskAfter(ctx, "a1", []model.TaskID{"a9"})
		})
		h.addTask(ownerTask("a9"))
		h.sql(`UPDATE tasks SET state = 'paused' WHERE id = 'a9'`)
		h.start()
		h.quiet()
		h.sql(`UPDATE runs SET state = 'bogus' WHERE task_id = 'a1'`)
		h.addTask(ownerTask("a2"))
		h.until(func() bool { return h.logged(stepFailed)() || len(h.runs("a2")) > 0 })
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1's runs are unreadable", len(runs))
		}
	})
}
