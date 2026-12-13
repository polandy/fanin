package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

func TestExpeditedLanePassesCIHold(t *testing.T) {
	t.Run("MG-8_an_expedited_fix_lane_task_starts_under_a_ci_hold_and_its_merge_is_admitted", func(t *testing.T) {
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r := newMergeRig(t, mergeConfig())
		r.baseCI = base
		r.addTask(ownerTask("f1"))
		r.holdOnFix()
		r.addTask(ownerTask("b1"))
		r.expedite("b1")
		r.addTask(ownerTask("c1"))
		r.laneTask("d1")
		r.start()
		r.until(r.runIn(RunID("f1", 1), model.RunWorking))
		r.quiet()
		if runs := r.runs("b1"); len(runs) != 1 {
			t.Fatalf("runs of b1 = %+v, want the expedited fix-lane task started under the ci hold", runs)
		}
		r.reportOwnerPR("b1", prNumber)
		r.until(r.taskIn("b1", model.TaskDone))
		for _, id := range []model.TaskID{"c1", "d1"} {
			if runs := r.runs(id); len(runs) != 0 {
				t.Errorf("runs of %s = %+v, want none under the ci hold", id, runs)
			}
		}
		if got := r.events("b1", model.EventHoldPassed); len(got) != 1 {
			t.Errorf("hold_passed events of b1 = %q, want one", got)
		}
		if got := r.events("b1", model.EventMergeAdmitted); len(got) != 1 {
			t.Errorf("merge_admitted events of b1 = %q, want one", got)
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the ci hold kept for its own recheck", hs)
		}
	})
}
