package sched

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// laneRig is a rig with a red base, a ci hold on f1 and green PRs of a1 (not fix lane) and a2 (fix lane).
func laneRig(t *testing.T) (*mergeRig, model.Hold) {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
	r.start()
	r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
	h := r.queuedFixHold()
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskFixLane(ctx, "a2", false) })
	return r, h
}

// see SCENARIOS MG-19
func TestCIHoldAdmitsFixLane(t *testing.T) {
	parallel(t)
	t.Run("MG-19_a_fix_lane_PR_other_than_the_fix_task_merges_under_a_ci_hold_and_the_hold_stays", func(t *testing.T) {
		r, h := laneRig(t)
		r.goMerge("a2")
		r.until(r.taskIn("a2", model.TaskDone))
		want := fmt.Sprintf(model.MergeAdmittedDetail, h.ID)
		if got := r.events("a2", model.EventMergeAdmitted); len(got) != 1 || got[0] != want {
			t.Errorf("merge_admitted events = %q, want [%q]", got, want)
		}
		if got := r.events("a2", model.EventMergeHeld); len(got) != 0 {
			t.Errorf("merge_held events = %q, want none", got)
		}
		hs := r.holds()
		if len(hs) != 1 || hs[0].ID != h.ID {
			t.Errorf("holds = %+v, want only hold %s, lifted by its own recheck", hs, h.ID)
		}
	})

	t.Run("MG-19_a_PR_outside_the_fix_lane_stays_held_by_the_ci_hold", func(t *testing.T) {
		r, h := laneRig(t)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		if got := r.events("a1", model.EventMergeHeld)[0]; !strings.Contains(got, "hold "+h.ID) {
			t.Errorf("held = %q, want it to name ci hold %s", got, h.ID)
		}
		if got := r.events("a1", model.EventMergeAdmitted); len(got) != 0 {
			t.Errorf("merge_admitted events = %q, want none", got)
		}
		if st := r.task("a1").State; st == model.TaskDone {
			t.Errorf("a1 = %s, want it held", st)
		}
	})

	t.Run("MG-19_a_merge_hold_still_holds_a_fix_lane_PR", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.start()
		r.readyAll([]model.TaskID{"a2"}, prSecond)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetTaskFixLane(ctx, "a2", false); err != nil {
				return err
			}
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "merge hold under test"})
			return err
		})
		r.goMerge("a2")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		if got := r.events("a2", model.EventMergeAdmitted); len(got) != 0 {
			t.Errorf("merge_admitted events = %q, want none", got)
		}
		if st := r.task("a2").State; st == model.TaskDone {
			t.Errorf("a2 = %s, want it held by the merge hold", st)
		}
	})
}
