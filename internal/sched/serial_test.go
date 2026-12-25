package sched

import (
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// serialPR is the PR the asking task of a serial project holds open.
const serialPR = 860

// serialHarness is a one-slot project with room for two active and two parked PRs, so only the serial rule can hold
// a second task back; serial false is the same project without it.
func serialHarness(t *testing.T, serial bool) *harness {
	t.Helper()
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 1, 2, 2, serial
	return newHarness(t, cfg)
}

// askOwner has the working run of id ask the owner, as fanin_ask does, and waits for its question_asked event.
func (h *harness) askOwner(svc *owner.Service, id model.TaskID) {
	h.t.Helper()
	run := h.run(RunID(id, 1))
	if _, err := svc.Ask(h.t.Context(), model.OwnerQuestion{Cause: model.StopOther, TaskID: id, RunID: run.ID,
		Question: "widen the scope?", Options: []model.Option{{Label: "widen"}, {Label: "keep"}}}); err != nil {
		h.t.Fatal(err)
	}
	h.until(h.taskIn(id, model.TaskNeedsOwner))
	if got := h.events(id, model.EventQuestionAsked); len(got) != 1 {
		h.t.Fatalf("%s question_asked = %q, want one", id, got)
	}
}

// assertQueued checks, after a full step, that id is still queued and never got a run_started event.
func (h *harness) assertQueued(id model.TaskID) {
	h.t.Helper()
	h.quiet()
	if got := h.task(id).State; got != model.TaskQueued {
		h.t.Errorf("%s state = %s, want %s", id, got, model.TaskQueued)
	}
	if got := h.events(id, model.EventRunStarted); len(got) != 0 {
		h.t.Errorf("%s run_started = %q, want none while the project's task is open", id, got)
	}
}

// see SCENARIOS CH-58
func TestSerialProjectHoldsItsSlot(t *testing.T) {
	parallel(t)
	t.Run("CH-58_a_task_asking_before_its_PR_keeps_a_high_task_queued", func(t *testing.T) {
		h := serialHarness(t, true)
		svc := h.withOwner()
		h.start()
		h.startOwner("a1")
		h.askOwner(svc, "a1")
		h.addTask(highTask(ownerTask("a2")))
		h.assertQueued("a2")
	})

	t.Run("CH-58_a_task_asking_with_its_PR_open_keeps_a_high_task_queued", func(t *testing.T) {
		h := serialHarness(t, true)
		svc := h.withOwner()
		h.start()
		h.startOwner("a1")
		h.sql(fmt.Sprintf(`UPDATE tasks SET pr = %d, branch = '%s' WHERE id = 'a1'`, serialPR, heldBranch))
		h.askOwner(svc, "a1")
		h.addTask(highTask(ownerTask("a2")))
		h.assertQueued("a2")
	})

	for _, state := range []model.TaskState{model.TaskNeedsOwner, model.TaskPaused, model.TaskFailed} {
		t.Run(fmt.Sprintf("CH-58_a_%s_PR_keeps_a_high_task_queued", state), func(t *testing.T) {
			h := serialHarness(t, true)
			h.seedOpenPR("a1", state)
			h.addTask(highTask(ownerTask("a2")))
			h.start()
			h.assertQueued("a2")
		})
	}

	t.Run("CH-58_a_gating_PR_keeps_a_task_queued_below_max_active_prs", func(t *testing.T) {
		h := serialHarness(t, true)
		h.seedGating("a1")
		h.addTask(ownerTask("a2"))
		h.start()
		h.assertQueued("a2")
	})

	t.Run("CH-58_the_fix_lane_still_starts", func(t *testing.T) {
		h := serialHarness(t, true)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.laneTask("f1")
		h.start()
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
	})
}

// see SCENARIOS CH-59
func TestSerialProjectFreesItsSlot(t *testing.T) {
	parallel(t)
	t.Run("CH-59_the_merge_of_the_asking_task_starts_the_next", func(t *testing.T) {
		h := serialHarness(t, true)
		svc := h.withOwner()
		h.start()
		h.startOwner("a1")
		h.askOwner(svc, "a1")
		h.addTask(highTask(ownerTask("a2")))
		h.assertQueued("a2")
		if _, err := svc.Answer(h.t.Context(), "a1", "1", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		h.until(h.taskIn("a1", model.TaskRunning))
		h.merge("a1")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-59_the_cancel_of_the_parked_task_starts_the_next", func(t *testing.T) {
		h := serialHarness(t, true)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.addTask(highTask(ownerTask("a2")))
		h.start()
		h.assertQueued("a2")
		h.cancelTask("a1")
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})

	t.Run("CH-59_without_serial_an_asking_task_frees_its_slot", func(t *testing.T) {
		h := serialHarness(t, false)
		svc := h.withOwner()
		h.start()
		h.startOwner("a1")
		h.askOwner(svc, "a1")
		h.addTask(highTask(ownerTask("a2")))
		h.until(h.runIn(RunID("a2", 1), model.RunWorking))
	})
}
