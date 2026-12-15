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
	for _, c := range []struct {
		name string
		fix  bool
	}{{"GH-42_done_pr_of_a_pr_task", false}, {"GH-42_done_pr_of_a_fix_task_for_red_main", true}} {
		t.Run(c.name, func(t *testing.T) {
			r, _ := gatingRig(t, c.fix)
			if got := r.task("a1").PR; got != prNumber {
				t.Errorf("PR of the gating task = %d, want %d", got, prNumber)
			}
		})
	}
}

func TestGateRefusesTaskWithoutPR(t *testing.T) {
	t.Run("GH-43_a_gating_task_without_pr_is_refused_and_recorded", func(t *testing.T) {
		r, _ := gatingRig(t, true)
		r.sql(`UPDATE tasks SET pr = 0 WHERE id = 'a1'`)
		r.advance(ReconcileEvery)
		r.until(func() bool { return len(r.events("a1", model.EventGateRefused)) > 0 })
		if got := len(r.events("a1", model.EventGateRefused)); got != 1 {
			t.Errorf("gate_refused events = %d, want 1", got)
		}
	})
}
