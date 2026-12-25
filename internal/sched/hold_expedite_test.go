package sched

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestExpeditedLanePassesCIHold(t *testing.T) {
	parallel(t)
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

// see SCENARIOS OA-103
func TestReplacementOfAnExpeditedTaskPassesCIHold(t *testing.T) {
	parallel(t)
	heldRig := func(t *testing.T) *mergeRig {
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r := newMergeRig(t, mergeConfig())
		r.baseCI = base
		r.addTask(ownerTask("f1"))
		r.holdOnFix()
		return r
	}
	replace := func(r *mergeRig, old, repl model.TaskID) {
		r.t.Helper()
		r.addTask(ownerTask(repl))
		if err := r.owner().Cancel(context.Background(), old, repl, "scope owned elsewhere"); err != nil {
			r.t.Fatal(err)
		}
	}
	startsHeld := func(t *testing.T, r *mergeRig, want map[model.TaskID]int) {
		t.Helper()
		r.start()
		r.until(r.runIn(RunID("f1", 1), model.RunWorking))
		r.quiet()
		for id, n := range want {
			if runs := r.runs(id); len(runs) != n {
				t.Errorf("runs of %s = %+v, want %d under the ci hold", id, runs, n)
			}
		}
	}
	t.Run("OA-103_the_replacement_of_an_expedited_task_starts_under_a_ci_hold", func(t *testing.T) {
		r := heldRig(t)
		r.addTask(ownerTask("b1"))
		r.expedite("b1")
		replace(r, "b1", "r1")
		startsHeld(t, r, map[model.TaskID]int{"r1": 1})
	})
	t.Run("OA-103_a_lane_task_that_was_not_expedited_passes_nothing_on", func(t *testing.T) {
		r := heldRig(t)
		r.laneTask("d1")
		replace(r, "d1", "r1")
		startsHeld(t, r, map[model.TaskID]int{"r1": 0})
		if got := r.events("r1", model.EventTaskExpedited); len(got) != 0 {
			t.Errorf("task_expedited events of r1 = %q, want none", got)
		}
	})
	t.Run("OA-103_a_replacement_of_a_replacement_keeps_the_expedite", func(t *testing.T) {
		r := heldRig(t)
		r.addTask(ownerTask("b1"))
		r.expedite("b1")
		replace(r, "b1", "r1")
		replace(r, "r1", "r2")
		startsHeld(t, r, map[model.TaskID]int{"r2": 1})
		want := []string{model.ExpediteDetail + expediteWhy + " from r1"}
		if d := cmp.Diff(want, r.events("r2", model.EventTaskExpedited)); d != "" {
			t.Errorf("task_expedited events of r2 (-want +got):\n%s", d)
		}
	})
	t.Run("OA-103_a_stop_hold_still_stops_the_replacement", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.addTask(ownerTask("b1"))
		r.expedite("b1")
		replace(r, "b1", "r1")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldStop, Reason: "owner stop"})
			return err
		})
		r.start()
		r.quiet()
		if runs := r.runs("r1"); len(runs) != 0 {
			t.Errorf("runs of r1 = %+v, want none under the stop hold", runs)
		}
		if got := r.events("r1", model.EventTaskExpedited); len(got) != 1 {
			t.Errorf("task_expedited events of r1 = %q, want the inherited one", got)
		}
	})
}
