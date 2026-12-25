package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/triage"
)

// see SCENARIOS SF-102, SF-107: fanind sets found_by on the fix tasks it queues itself.
func TestFoundBySF102(t *testing.T) {
	t.Run("SF-102_the_fix_task_of_a_ci_hold_carries_ci_main", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || hs[0].FixTask == "" {
			t.Fatalf("holds = %+v, want one ci hold with a fix task", hs)
		}
		if got := r.task(hs[0].FixTask).FoundBy; got != model.FoundByCIMain {
			t.Errorf("fix task found_by = %q, want %s", got, model.FoundByCIMain)
		}
		if got := r.task("a1").FoundBy; got != "" {
			t.Errorf("held task found_by = %q, want none", got)
		}
	})
	t.Run("SF-107_a_red_outside_the_diff_fix_carries_gate_other", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.start()
		a1 := r.startPR("a1", "")
		a2 := r.startPR("a2", "")
		r.report(a1, verifyRed("12"))
		r.nudgedWith(a1, 1)
		r.report(a2, verifyRed("40"))
		r.nudgedWith(a2, 1)
		fixes := r.fixTasks()
		if len(fixes) != 1 || fixes[0].FoundBy != model.FoundByGateOther {
			t.Errorf("fix tasks = %+v, want one found by %s", fixes, model.FoundByGateOther)
		}
	})
	t.Run("SF-107_the_fix_of_a_flaky_triage_carries_gate_other", func(t *testing.T) {
		const log = "test\tRun tests\t2026-12-01T10:00:00Z --- FAIL: TestGrid (0.01s)\n" +
			"test\tRun tests\t2026-12-01T10:00:00Z FAIL\tex.com/p\t0.1s\n"
		flaky := triage.Result{Class: triage.ClassFlaky, Diagnosis: "locator.click timed out"}
		r, _ := triageRigMain(t, "", &fakeTriager{res: flaky}, &fakeFailLog{log: log},
			&fakeMainTests{res: MainTest{Head: "abc1234"}})
		a1 := r.startPR("a1", "")
		r.redRound(a1, 1)
		r.redRound(a1, 2)
		r.reportEdited(a1)
		r.nudgedWith(a1, 3)
		fixes := r.fixTasks()
		if len(fixes) != 1 || fixes[0].FoundBy != model.FoundByGateOther {
			t.Errorf("fix tasks = %+v, want one found by %s", fixes, model.FoundByGateOther)
		}
		if got := r.task("a1").FoundBy; got != "" {
			t.Errorf("triaged task found_by = %q, want none", got)
		}
	})
}
