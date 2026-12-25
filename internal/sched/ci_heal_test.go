package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// healRig has two green PRs waiting for the go and a ci hold on redSHA whose fix task f1 reported nothing.
func healRig(t *testing.T, base *fakeBaseCI) *mergeRig {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	r.baseCI = base
	r.start()
	fix := r.startPR("f1", "")
	r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
	r.holdOnFix()
	r.report(fix, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
	r.until(r.taskIn("f1", model.TaskNeedsOwner))
	return r
}

// holdOnFix holds the project's CI on the running task f1.
func (r *mergeRig) holdOnFix() {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: CIFixTitle + baseMain,
			FixTask: "f1", BaseSHA: redSHA})
		return err
	})
}

func TestHealingMerge(t *testing.T) {
	parallel(t)
	t.Run("MG-18_a_green_PR_merges_under_the_hold_once_the_fix_task_found_no_code_defect", func(t *testing.T) {
		r := healRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase()}})
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if len(r.holds()) != 1 {
			t.Errorf("holds = %+v, want the hold to stand until the base reads green", r.holds())
		}
	})

	t.Run("MG-18_the_next_read_of_a_green_base_clears_the_hold_without_the_owner", func(t *testing.T) {
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r := healRig(t, base)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		base.set(greenBase())
		r.until(func() bool { _, ok := r.timers("f1")[TimerCIHold]; return ok })
		r.advance(CIHoldRecheck)
		r.until(func() bool { return len(r.holds()) == 0 })
	})

	t.Run("MG-18_a_red_that_the_healing_merge_did_not_heal_keeps_the_hold_and_the_next_merge", func(t *testing.T) {
		healed := redBase()
		healed.SHA = redSHA2
		// the fix task's nothing reads the base once (MG-35), the healing merge once, then a2's merge
		r := healRig(t, &fakeBaseCI{answers: []forge.BranchHead{redBase(), redBase(), healed}})
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.goMerge("a2")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
	})

	t.Run("MG-18_a_fix_task_that_has_not_reported_keeps_the_merge_held", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.startPR("f1", "")
		r.readyAll([]model.TaskID{"a1"}, prNumber)
		r.holdOnFix()
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		r.noMerge()
	})
}

func TestCIFixPromptSaysHowToLand(t *testing.T) {
	parallel(t)
	t.Run("MG-18_the_fix_task_prompt_asks_for_a_commit_of_its_own_when_no_code_fixes_the_red", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.readyAll([]model.TaskID{"a1"}, prNumber)
		r.goMerge("a1")
		r.until(func() bool { return len(r.holds()) == 1 })
		task, err := r.st.Task(t.Context(), r.holds()[0].FixTask)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"dated docs note", "merges the fix PR under the hold"} {
			if !strings.Contains(task.Prompt, want) {
				t.Errorf("fix task prompt = %q, want it to contain %q", task.Prompt, want)
			}
		}
	})
}
