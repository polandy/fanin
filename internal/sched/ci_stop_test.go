package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

const (
	checkTrailer = "trailer"
	textNoDefect = "main is red only for the missing trailer"
)

// trailerRed is a base head red on the head-only check alone, plus extra failed checks.
func trailerRed(extra ...string) forge.BranchHead {
	head := forge.BranchHead{SHA: redSHA, Checks: []forge.Check{{Name: "ci", State: forge.CheckSuccess},
		{Name: checkTrailer, State: forge.CheckFailure}}}
	for _, n := range extra {
		head.Checks = append(head.Checks, forge.Check{Name: n, State: forge.CheckFailure})
	}
	return head
}

// fixHoldRunning starts PR task f1 and holds the project's CI on it.
func (r *mergeRig) fixHoldRunning() model.Run {
	r.t.Helper()
	run := r.startPR("f1", "")
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: CIFixTitle + baseMain,
			FixTask: "f1", BaseSHA: redSHA})
		return err
	})
	return run
}

func TestCIFixNothing(t *testing.T) {
	parallel(t)
	t.Run("MG-8_a_fix_task_that_reports_nothing_keeps_the_hold_and_asks_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		run := r.fixHoldRunning()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskNeedsOwner))
		if got, want := r.lastDetail("f1"), CIFixNothingDetail+textNoDefect; got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if hs := r.holds(); len(hs) != 1 || hs[0].FixTask != "f1" {
			t.Errorf("holds = %+v, want the hold on f1 to stand", hs)
		}
		if n := r.ciHoldsSet(); n != 1 {
			t.Errorf("hold_set events = %d, want 1", n)
		}
		if got := r.taskIDs(); len(got) != 1 {
			t.Errorf("open tasks = %v, want no new fix task", got)
		}
	})

	t.Run("MG-8_a_task_that_is_no_fix_task_still_ends_idle_on_nothing", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.startPR("a1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: "x", FixTask: "other"})
			return err
		})
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("a1", model.TaskDone))
		if got, want := r.lastDetail("a1"), IdleDetail+textNoDefect; got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
	})
}

func TestCIFixNothingAsksOwner(t *testing.T) {
	parallel(t)
	t.Run("MG-17_a_fix_task_that_reports_nothing_asks_lift_requeue_or_keep_and_the_hold_stays_until_answered", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		const fix = model.TaskID("f1")
		run := r.fixHoldRunning()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn(fix, model.TaskNeedsOwner))
		var q model.OwnerQuestion
		r.until(func() bool {
			qs, err := r.st.TaskQuestions(t.Context(), fix)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range qs {
				if c.Kind == model.QuestionStuck && c.AnsweredAt.IsZero() {
					q = c
					return true
				}
			}
			return false
		})
		var labels []string
		for _, o := range q.Options {
			labels = append(labels, o.Label)
		}
		want := []string{owner.StuckLiftCIHold, owner.StuckRequeueCIFix, owner.StuckKeepCIHold}
		if diff := cmp.Diff(want, labels); diff != "" {
			t.Errorf("options (-want +got):\n%s", diff)
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept until answered", hs)
		}
	})
}

func TestHeadOnlyCheckMergesThroughHold(t *testing.T) {
	parallel(t)
	cfgWith := func(t *testing.T) *mergeRig {
		cfg := mergeConfig()
		cfg.Projects[0].Merge.HeadOnlyChecks = []string{checkTrailer}
		return prRig(t, cfg)
	}

	t.Run("MG-8_a_green_PR_merges_through_a_hold_whose_red_check_judges_only_the_head", func(t *testing.T) {
		r := cfgWith(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{trailerRed()}}
		r.start()
		run := r.startPR("a1", "")
		r.fixHoldRunning()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.log.all(); len(got) == 0 {
			t.Errorf("merges = %v, want the PR merged", got)
		}
	})

	t.Run("MG-8_a_head_only_red_base_opens_no_hold", func(t *testing.T) {
		r := cfgWith(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{trailerRed()}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if n := r.ciHoldsSet(); n != 0 {
			t.Errorf("hold_set events = %d, want none", n)
		}
	})

	t.Run("MG-8_another_red_check_keeps_the_merge_held", func(t *testing.T) {
		r := cfgWith(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{trailerRed(checkBuild)}}
		r.start()
		run := r.startPR("a1", "")
		r.fixHoldRunning()
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		r.noMerge()
	})

	t.Run("MG-8_without_the_setting_a_head_only_red_holds_the_merge", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{trailerRed()}}
		r.start()
		run := r.startPR("a1", "")
		r.fixHoldRunning()
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		r.noMerge()
	})

	t.Run("MG-8_a_merge_hold_still_holds_a_head_only_red_merge", func(t *testing.T) {
		r := cfgWith(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{trailerRed()}}
		r.start()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldMerge, Reason: "hook"})
			return err
		})
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		r.noMerge()
	})

	t.Run("MG-8_an_unreadable_base_still_goes_to_the_owner", func(t *testing.T) {
		r := cfgWith(t)
		r.baseCI = &fakeBaseCI{err: errBaseCI}
		r.start()
		run := r.startPR("a1", "")
		r.fixHoldRunning()
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		r.noMerge()
	})
}

func TestMergedOutsideLeavesGating(t *testing.T) {
	parallel(t)
	mergedPR := func() forge.PR {
		pr := greenPR()
		pr.State = forge.StateMerged
		return pr
	}

	t.Run("MG-8_a_task_whose_PR_was_merged_elsewhere_is_marked_merged", func(t *testing.T) {
		r := prRig(t, mergeConfig(), mergedPR())
		r.ciFixes = &fakeCIFixes{merged: map[int]bool{prNumber: true}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, MergedOutsideDetail) {
			t.Errorf("task detail = %q, want %q...", got, MergedOutsideDetail)
		}
		if evs := r.events("a1", model.EventMerged); len(evs) != 1 || evs[0] != MergedOutsideDetail+"42" {
			t.Errorf("merged events = %q, want one %q", evs, MergedOutsideDetail+"42")
		}
		if got := r.attrs("a1", model.EventMerged); len(got) != 1 || got[0][model.AttrPR] != "42" {
			t.Errorf("merged attrs = %v, want pr 42 (VF-29)", got)
		}
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("run state = %s, want %s", got, model.RunSucceeded)
		}
		r.noMerge()
	})

	t.Run("MG-8_a_fix_task_merged_elsewhere_lifts_its_hold_and_cancels_the_unstarted_fixes", func(t *testing.T) {
		r := prRig(t, mergeConfig(), mergedPR())
		r.ciFixes = &fakeCIFixes{merged: map[int]bool{prNumber: true}}
		r.start()
		run := r.startPR("f1", "")
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			dupe := ownerTask("d1")
			dupe.Project, dupe.Shape, dupe.Title = projAlpha, model.ShapePR, CIFixTitle+baseMain+": other"
			if err := tx.CreateTask(ctx, dupe); err != nil {
				return err
			}
			_, err := tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: CIFixTitle + baseMain,
				FixTask: "f1", BaseSHA: redSHA})
			return err
		})
		r.report(run, donePR)
		r.until(r.taskIn("f1", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want the hold lifted", hs)
		}
		r.until(r.taskIn("d1", model.TaskCanceled))
	})

	t.Run("MG-8_without_a_merge_reader_a_closed_PR_goes_to_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig(), mergedPR())
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})

	t.Run("MG-8_a_closed_unmerged_PR_goes_to_the_owner", func(t *testing.T) {
		pr := mergedPR()
		pr.State = forge.StateClosed
		r := prRig(t, mergeConfig(), pr)
		r.ciFixes = &fakeCIFixes{}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})

	t.Run("MG-8_an_unreadable_merge_state_goes_to_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig(), mergedPR())
		r.ciFixes = &fakeCIFixes{err: errBaseCI}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
	})
}
