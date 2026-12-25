package sched

import (
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// optimisticHarness is a two-slot serial project with serial_parallel optimistic and room for one active and one
// parked PR, which must not count.
func optimisticHarness(t *testing.T) *harness {
	t.Helper()
	cfg := testConfig()
	p := &cfg.Projects[0]
	p.MaxParallel, p.MaxActivePRs, p.MaxParkedPRs, p.Serial = 2, 1, 1, true
	p.SerialParallel = config.SerialParallelOptimistic
	return newHarness(t, cfg)
}

// assertStarted checks that id got one run_started event: the positive signal next to assertQueued.
func (h *harness) assertStarted(id model.TaskID) {
	h.t.Helper()
	if got := h.events(id, model.EventRunStarted); len(got) != 1 {
		h.t.Errorf("%s run_started = %q, want one", id, got)
	}
}

// optimisticWait is the waiting text of a task behind two holders, the first of them a1.
const optimisticWait = "waits on a1: serial project, 2 tasks hold it, max_parallel reached"

// assertHoldersWait checks that the published queue names the holders at max_parallel as what id waits on; a run of
// id ends the wait, so a wrong start fails at once.
func (h *harness) assertHoldersWait(id model.TaskID) {
	h.t.Helper()
	var text string
	h.onLoopUntil(func() bool {
		for _, q := range h.s.Queues() {
			for _, e := range q.Entries {
				if e.Task.ID == id && e.Wait != nil {
					text = e.Wait.Text
				}
			}
		}
		return text == optimisticWait || len(h.runs(id)) > 0
	})
	if text != optimisticWait {
		h.t.Errorf("%s queue wait = %q, want %q", id, text, optimisticWait)
	}
}

// see SCENARIOS CH-91
func TestSerialOptimisticAdmits(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name  string
		paths []string
	}{
		{"CH-91_a_task_with_overlapping_paths_takes_the_second_slot", []string{"src/a.vue"}},
		{"CH-91_a_task_without_allowed_paths_takes_the_second_slot", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := optimisticHarness(t)
			h.start()
			h.addTask(withPaths("a1", "src/**"))
			h.until(h.runIn(RunID("a1", 1), model.RunWorking))
			h.addTask(withPaths("a2", tc.paths...))
			h.until(h.runIn(RunID("a2", 1), model.RunWorking))
		})
	}
}

// see SCENARIOS CH-92
func TestSerialOptimisticCap(t *testing.T) {
	parallel(t)
	// twoRunning has a1 and a2 running and a3 queued behind them.
	twoRunning := func(t *testing.T) *harness {
		h := optimisticHarness(t)
		h.start()
		h.startOwner("a1")
		h.startOwner("a2")
		h.addTask(highTask(withPaths("a3", "web/")))
		h.assertQueued("a3")
		h.assertStarted("a2")
		return h
	}
	t.Run("CH-92_the_merge_of_a_holder_starts_the_waiting_task", func(t *testing.T) {
		h := twoRunning(t)
		h.merge("a1")
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
	})
	t.Run("CH-92_the_cancel_of_a_holder_starts_the_waiting_task", func(t *testing.T) {
		h := twoRunning(t)
		h.cancelTask("a1")
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
	})

	for _, state := range []model.TaskState{model.TaskNeedsOwner, model.TaskPaused, model.TaskFailed} {
		t.Run(fmt.Sprintf("CH-92_a_%s_holder_still_counts", state), func(t *testing.T) {
			h := optimisticHarness(t)
			h.seedOpenPR("a1", state)
			h.start()
			h.startOwner("a2")
			h.addTask(withPaths("a3", "web/"))
			h.assertHoldersWait("a3")
			h.assertQueued("a3")
			h.assertStarted("a2")
			h.cancelTask("a1")
			h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		})
	}

	t.Run("CH-92_the_fix_lane_starts_at_the_cap", func(t *testing.T) {
		h := optimisticHarness(t)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.start()
		h.startOwner("a2")
		h.addTask(ownerTask("a3"))
		h.laneTask("f1")
		h.until(h.runIn(RunID("f1", 1), model.RunWorking))
		h.assertQueued("a3")
	})
}

// see SCENARIOS CH-92: the count of holders fails closed and comes from the store.
func TestSerialOptimisticFailures(t *testing.T) {
	parallel(t)
	t.Run("CH-92_an_unreadable_holder_run_fails_the_step_and_starts_nothing", func(t *testing.T) {
		h := optimisticHarness(t)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.start()
		h.quiet()
		h.sql(`UPDATE runs SET state = 'bogus' WHERE task_id = 'a1'`)
		h.addTask(ownerTask("a2"))
		h.until(func() bool { return h.logged(stepFailed)() || len(h.runs("a2")) > 0 })
		if runs := h.runs("a2"); len(runs) != 0 {
			t.Errorf("a2 runs = %d, want none while a1's runs are unreadable", len(runs))
		}
	})

	t.Run("CH-92_a_restart_after_a_holders_merge_starts_one_waiting_task", func(t *testing.T) {
		h := optimisticHarness(t)
		h.seedOpenPR("a1", model.TaskNeedsOwner)
		h.start()
		h.startOwner("a2")
		h.addTask(ownerTask("a3"))
		h.assertQueued("a3")
		h.addTask(ownerTask("a4"))
		h.assertQueued("a4")
		h.stop()
		h.sql(`UPDATE tasks SET state = 'done' WHERE id = 'a1'`)
		h.restartWith(func(*fakeRuntime) {})
		h.until(h.runIn(RunID("a3", 1), model.RunWorking))
		h.assertQueued("a4")
	})
}
