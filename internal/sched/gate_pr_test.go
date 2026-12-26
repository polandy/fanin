package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// gatingRig reports done_pr of task a1 (a fix-lane task when fix is set) on a pending PR and waits until it gates.
func gatingRig(t *testing.T, fix bool) (*mergeRig, model.Run) {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg, pendingPR())
	r.start()
	task := ownerTask("a1")
	task.FixLane = fix
	r.addTask(task)
	r.until(r.runIn(RunID("a1", 1), model.RunWorking))
	run := r.run(RunID("a1", 1))
	r.report(run, donePR)
	r.until(r.taskIn("a1", model.TaskGating))
	return r, run
}

func TestGatingStoresPR(t *testing.T) {
	parallel(t)
	check := func(t *testing.T, fix bool) {
		r, _ := gatingRig(t, fix)
		if got := r.task("a1").PR; got != prNumber {
			t.Errorf("PR of the gating task = %d, want %d", got, prNumber)
		}
	}
	t.Run("GH-79_done_pr_of_a_pr_task", func(t *testing.T) { check(t, false) })
	t.Run("GH-79_done_pr_of_a_fix_task_for_red_main", func(t *testing.T) { check(t, true) })
}

func TestGateRefusesTaskWithoutPR(t *testing.T) {
	parallel(t)
	t.Run("GH-80_a_gating_task_without_pr_is_refused_and_recorded", func(t *testing.T) {
		r, _ := gatingRig(t, true)
		r.noBackground() // the first gate read has armed its timer before the clock moves
		r.sql(`UPDATE tasks SET pr = 0 WHERE id = 'a1'`)
		r.advance(ReconcileEvery)
		r.until(func() bool { return len(r.events("a1", model.EventGateRefused)) > 0 })
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if got := len(r.events("a1", model.EventGateRefused)); got != 1 {
			t.Errorf("gate_refused events = %d, want 1", got)
		}
	})
}

// A task that predates the stored PR still names it through its last done_pr run.
func TestTaskPRFallsBackToRun(t *testing.T) {
	parallel(t)
	t.Run("GH-79_a_task_without_a_stored_pr_reads_it_from_its_done_pr_run", func(t *testing.T) {
		h := newHarness(t, testConfig())
		h.seedOpenPR("a1", model.TaskRunning)
		s := wired(&Scheduler{d: Deps{Store: h.st}})
		got, err := s.taskPR(t.Context(), h.task("a1"))
		if err != nil || got != heldPR {
			t.Errorf("taskPR = %d, %v, want %d", got, err, heldPR)
		}
		h.sql(`UPDATE tasks SET pr = 5 WHERE id = 'a1'`)
		if got, err := s.taskPR(t.Context(), h.task("a1")); err != nil || got != 5 {
			t.Errorf("taskPR with a stored PR = %d, %v, want 5", got, err)
		}
	})
}
