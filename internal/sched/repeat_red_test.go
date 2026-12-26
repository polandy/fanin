package sched

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// buildRedPR is a PR at head whose only red check is build.
func buildRedPR(head string) forge.PR {
	pr := headed(greenPR(), head)
	pr.Checks[0].Name, pr.Checks[0].State = checkBuild, forge.CheckFailure
	return pr
}

// repeatRun spends run 1 of a1 on the red head and lets run 2 report the same head through report.
func (r *mergeRig) repeatRun(report func(model.Run)) (run1, run2 model.Run) {
	r.t.Helper()
	run1 = r.startPR("a1", "")
	for i := 1; i <= testBudgets.FixRoundsPerRun; i++ {
		r.redRound(run1, i)
	}
	r.reportEdited(run1)
	r.until(r.runIn(RunID("a1", 2), model.RunWorking))
	run2 = r.run(RunID("a1", 2))
	report(run2)
	return run1, run2
}

// reportSame reports the unchanged PR of run.
func (r *mergeRig) reportSame(run model.Run) {
	r.t.Helper()
	r.report(run, donePR)
}

// see SCENARIOS GH-32
func TestPRRepeatRed(t *testing.T) {
	parallel(t)
	t.Run("GH-32_the_same_head_with_the_same_red_check_twice_opens_a_ci_hold_and_starts_no_third_run", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.repeatRun(r.reportSame)
		r.until(r.taskIn("a1", model.TaskPaused))
		hs := r.holds()
		if len(hs) != 1 || hs[0].Kind != model.HoldCI {
			t.Fatalf("holds = %+v, want one ci hold", hs)
		}
		fix := r.task(hs[0].FixTask)
		if !strings.HasPrefix(fix.Title, CIFixTitle) || !strings.Contains(fix.Title, checkBuild) {
			t.Errorf("fix task title = %q, want a ci fix of %s", fix.Title, checkBuild)
		}
		if runs := r.runs("a1"); len(runs) != 2 {
			t.Errorf("runs of a1 = %d, want 2: no third run on the same head", len(runs))
		}
		if got := r.events("a1", model.EventHoldSet); len(got) > 1 {
			t.Errorf("hold_set events = %q, want one for the decision", got)
		}
		r.noMerge()
	})

	t.Run("GH-32_a_new_head_opens_no_hold_and_is_left_to_the_red_cause_breaker", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		run1 := r.startPR("a1", "")
		for i := 1; i <= testBudgets.FixRoundsPerRun; i++ {
			r.redRound(run1, i)
		}
		r.reportEdited(run1)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.f.answer(buildRedPR("h2"))
		run2 := r.run(RunID("a1", 2))
		r.report(run2, donePR)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none for a new head", hs)
		}
	})

	t.Run("GH-32_a_red_check_the_base_does_not_share_is_answered_as_GH-109_and_opens_no_hold", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.f.files = []string{"internal/x/x.go"}
		r.start()
		_, run2 := r.repeatRun(r.reportSame)
		r.nudgedWith(run2, 1)
		if got := r.events("a1", model.EventWorkerNudged); got[len(got)-1] != noPushNudge {
			t.Errorf("nudges = %q, want %s last", got, noPushNudge)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none: the check is the diff's own", hs)
		}
		if runs := r.runs("a1"); len(runs) != 2 {
			t.Errorf("runs of a1 = %d, want 2", len(runs))
		}
	})

	t.Run("GH-32_an_unreadable_base_asks_the_owner_and_opens_no_hold", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{err: errBaseCI}
		r.start()
		r.repeatRun(r.reportSame)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none on an unreadable base", hs)
		}
	})

	t.Run("GH-32_a_hand_queued_fix_of_the_same_check_is_the_one_the_hold_points_at", func(t *testing.T) {
		r := prRig(t, mergeConfig(), buildRedPR("h1"))
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		hand := ownerTask("f9")
		hand.Title = CIFixTitle + baseMain + ": " + checkBuild
		r.start()
		r.addTask(hand)
		r.repeatRun(r.reportSame)
		r.until(r.taskIn("a1", model.TaskPaused))
		hs := r.holds()
		if len(hs) != 1 || hs[0].FixTask != "f9" {
			t.Errorf("holds = %+v, want one pointing at f9", hs)
		}
	})
}
