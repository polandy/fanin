package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// sharedRig is a hold rig on a green base whose shared-red detector opens a hold on two PRs red on one cause.
func sharedRig(t *testing.T, fails *fakeFailLog, maxActive int) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].MaxActivePRs = maxActive
	cfg.Projects[0].MaxParkedPRs = 2
	cfg.Projects[0].SharedRedMinPRs = 2
	r := prRig(t, cfg)
	r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
	r.failLog = fails
	return r
}

// laneTasks are the fix-lane tasks of alpha.
func (r *mergeRig) laneTasks() []model.Task {
	r.t.Helper()
	tasks, err := r.st.ProjectTasks(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []model.Task
	for _, task := range tasks {
		if task.FixLane {
			out = append(out, task)
		}
	}
	return out
}

// sharedHold opens the shared-red hold with three PRs red on holdLog: a1 takes its fix round, then a2 opens the
// hold and parks, a3 parks, and a1 parks on its next red; it returns the runs and the hold.
func (r *mergeRig) sharedHold() ([]model.Run, model.Hold) {
	r.t.Helper()
	runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", ""), r.startPR("a3", "")}
	r.reportRed(runs[0], 50, checkBuild)
	r.nudgedWith(runs[0], 1)
	r.until(r.runIn(runs[0].ID, model.RunWorking))
	if hs := r.holds(); len(hs) != 0 {
		r.t.Fatalf("holds after one red PR = %+v, want none", hs)
	}
	r.reportRed(runs[1], 51, checkBuild)
	r.reportRed(runs[2], 52, checkBuild)
	r.holdParked(runs[1:]...)
	r.report(runs[0], model.Result{Kind: model.ResultDonePR, PR: 50})
	r.until(r.taskIn("a1", model.TaskPaused))
	hs := r.holds()
	if len(hs) != 1 {
		r.t.Fatalf("holds = %+v, want one", hs)
	}
	return runs, hs[0]
}

func TestSharedRed(t *testing.T) {
	parallel(t)
	t.Run("FX-3_three_PRs_red_on_one_cause_open_one_hold_one_fix_and_park_and_a_fourth_adds_no_fix", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 4)
		r.start()
		run4 := r.startPR("a4", "")
		_, h := r.sharedHold()
		if h.Kind != model.HoldCI || h.Scope != model.HoldScopeBranches || !strings.HasPrefix(h.Reason, model.SharedRedPrefix) {
			t.Errorf("hold = %+v, want a branches ci hold with the shared-red reason", h)
		}
		if waits, err := r.st.TaskSuspectWaits(t.Context(), "a1"); err != nil || len(waits) == 0 {
			t.Errorf("suspect waits of a1 = %v (%v), want one", waits, err)
		}
		fixes := r.laneTasks()
		if len(fixes) != 1 || fixes[0].ID != h.FixTask {
			t.Fatalf("fix tasks = %+v, want one, the hold's %s", fixes, h.FixTask)
		}
		fix := fixes[0]
		if !fix.OwnerTask || fix.Priority != model.PriorityHigh {
			t.Errorf("fix task = %+v, want an owner task of priority high", fix)
		}
		for _, want := range []string{"#50", "#51", "TestA"} {
			if !strings.Contains(fix.Prompt, want) {
				t.Errorf("fix prompt lacks %q:\n%s", want, fix.Prompt)
			}
		}
		if got := r.events(fix.ID, model.EventSharedRedOpened); len(got) != 1 {
			t.Errorf("shared_red_opened = %v, want one", got)
		}
		r.reportRed(run4, 53, checkBuild)
		r.holdParked(run4)
		if got := len(r.laneTasks()); got != 1 {
			t.Errorf("fix tasks after a fourth red PR = %d, want 1", got)
		}
		if got := len(r.holds()); got != 1 {
			t.Errorf("holds after a fourth red PR = %d, want 1", got)
		}
		if got := r.events(fix.ID, model.EventSharedRedOpened); len(got) != 1 {
			t.Errorf("shared_red_opened after a fourth = %v, want still one", got)
		}
	})

	t.Run("FX-3_a_lane_task_on_the_same_cause_is_the_fix_and_a_second_cause_folds_into_it", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{byPR: map[int]string{50: holdLog, 51: holdLog, 52: ownLog, 53: ownLog}}, 4)
		r.start()
		set := r.ciHoldOnBuild()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.LiftHold(ctx, set.ID); err != nil {
				return err
			}
			return tx.SetFixCause(ctx, "f1", model.FixCause{}.WithTests(holdTest))
		})
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", ""), r.startPR("a3", ""), r.startPR("a4", "")}
		r.reportRed(runs[0], 50, checkBuild)
		r.nudgedWith(runs[0], 1)
		r.reportRed(runs[1], 51, checkBuild)
		r.holdParked(runs[1])
		hs := r.holds()
		if len(hs) != 1 || hs[0].FixTask != "f1" {
			t.Fatalf("holds = %+v, want one on the lane task f1 that fixes the same test", hs)
		}
		r.reportRed(runs[2], 52, checkBuild)
		r.nudgedWith(runs[2], 1)
		r.reportRed(runs[3], 53, checkBuild)
		r.holdParked(runs[3])
		hs = r.holds()
		if len(hs) != 1 || hs[0].FixTask != "f1" {
			t.Fatalf("holds = %+v, want the one hold on f1", hs)
		}
		if diff := cmp.Diff([]int{50, 51, 52, 53}, hs[0].PRs); diff != "" {
			t.Errorf("hold PRs (-want +got):\n%s", diff)
		}
		if got := r.task("f1").Prompt; !strings.Contains(got, SharedRedFoldLead) || !strings.Contains(got, "TestB") {
			t.Errorf("f1 prompt does not name the folded cause:\n%s", got)
		}
		if got := r.events("f1", model.EventSharedRedOpened); len(got) != 2 {
			t.Errorf("shared_red_opened = %v, want the open and the fold", got)
		}
		if fx := r.laneTasks(); len(fx) != 1 {
			t.Errorf("fix tasks = %+v, want only f1", fx)
		}
	})

	t.Run("FX-3_one_red_PR_opens_nothing", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 4)
		r.start()
		run := r.startPR("a1", "")
		r.reportRed(run, 50, checkBuild)
		r.nudgedWith(run, 1)
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		if fx := r.laneTasks(); len(fx) != 0 {
			t.Errorf("fix tasks = %+v, want none", fx)
		}
	})

	t.Run("FX-3_two_PRs_red_on_one_check_for_different_tests_open_nothing", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{byPR: map[int]string{50: holdLog, 51: ownLog}}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		for i, run := range runs {
			r.reportRed(run, 50+i, checkBuild)
			r.nudgedWith(run, 1)
		}
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		if fx := r.laneTasks(); len(fx) != 0 {
			t.Errorf("fix tasks = %+v, want none", fx)
		}
	})

	t.Run("FX-3_an_unreadable_failed_log_opens_no_hold_and_says_so", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{err: errors.New("log gone")}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		for i, run := range runs {
			r.reportRed(run, 50+i, checkBuild)
			r.nudgedWith(run, 1)
			r.until(r.hasEvent(run.TaskID, model.EventSharedRedUnreadable))
		}
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	t.Run("FX-3_off_at_zero_opens_nothing", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 4)
		r.cfg.Projects[0].SharedRedMinPRs = 0
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		for i, run := range runs {
			r.reportRed(run, 50+i, checkBuild)
			r.nudgedWith(run, 1)
		}
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	t.Run("FX-3_replay_at_max_active_prs_3_the_fix_starts_and_its_merge_runs_the_PRs_again_without_a_question", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 3)
		r.ciFixes = &fakeCIFixes{}
		r.start()
		runs, h := r.sharedHold()
		r.until(r.runIn(RunID(h.FixTask, 1), model.RunWorking))
		for i := range runs {
			r.f.answerFor(caughtUpPR(50 + i))
		}
		r.f.answerFor(holdPR(holdFixPR))
		r.reportOwnerPR(h.FixTask, holdFixPR)
		r.until(r.taskIn(h.FixTask, model.TaskDone))
		r.until(func() bool { return len(r.holds()) == 0 })
		r.until(r.hasEvent(h.FixTask, model.EventSharedRedLifted))
		for _, run := range runs {
			r.until(r.taskIn(run.TaskID, model.TaskDone))
		}
		if qs := r.openQuestions(); len(qs) != 0 {
			t.Errorf("open questions = %+v, want none", qs)
		}
	})

	t.Run("FX-3_an_unwritable_hold_fails_the_step_and_parks_nothing", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		r.reportRed(runs[0], 50, checkBuild)
		r.nudgedWith(runs[0], 1)
		r.fault("holds", "INSERT")
		r.f.answerFor(holdPR(51, checkBuild))
		r.report(runs[1], model.Result{Kind: model.ResultDonePR, PR: 51})
		r.until(r.logged(stepFailed))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		if fx := r.laneTasks(); len(fx) != 0 {
			t.Errorf("fix tasks = %+v, want none: the fix and the hold are one transaction", fx)
		}
		if got := r.task("a2").State; got == model.TaskPaused {
			t.Errorf("a2 = %s, want not parked", got)
		}
	})

	t.Run("FX-3_an_unwritable_unreadable_event_fails_the_step", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{err: errors.New("log gone")}, 4)
		r.start()
		run := r.startPR("a1", "")
		r.sql(`CREATE TRIGGER fault_shared BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types WHERE name = '` +
			string(model.EventSharedRedUnreadable) + `') BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		r.f.answerFor(holdPR(50, checkBuild))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.until(r.logged(stepFailed))
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges = %q, want none while the event is unwritable", got)
		}
	})

	t.Run("FX-3_an_unwritable_fold_fails_the_step_and_keeps_the_hold", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{byPR: map[int]string{50: holdLog, 51: holdLog, 52: ownLog, 53: ownLog}}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", ""), r.startPR("a3", ""), r.startPR("a4", "")}
		r.reportRed(runs[0], 50, checkBuild)
		r.nudgedWith(runs[0], 1)
		r.reportRed(runs[1], 51, checkBuild)
		r.holdParked(runs[1])
		r.reportRed(runs[2], 52, checkBuild)
		r.nudgedWith(runs[2], 1)
		before := r.holds()
		r.fault("holds", "UPDATE")
		r.f.answerFor(holdPR(53, checkBuild))
		r.report(runs[3], model.Result{Kind: model.ResultDonePR, PR: 53})
		r.until(r.logged(stepFailed))
		if diff := cmp.Diff(before, r.holds()); diff != "" {
			t.Errorf("holds changed by a failed fold (-want +got):\n%s", diff)
		}
		if got := r.task("a4").State; got == model.TaskPaused {
			t.Errorf("a4 = %s, want not parked", got)
		}
	})

	t.Run("FX-3_a_red_PR_that_ended_counts_no_more", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		r.reportRed(runs[0], 50, checkBuild)
		r.nudgedWith(runs[0], 1)
		r.cancelTask("a1")
		r.until(r.taskIn("a1", model.TaskCanceled))
		r.reportRed(runs[1], 51, checkBuild)
		r.nudgedWith(runs[1], 1)
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	t.Run("FX-3_reds_whose_log_names_no_test_open_nothing", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: "FAIL\texample.com/p\t0.1s\n"}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		for i, run := range runs {
			r.reportRed(run, 50+i, checkBuild)
			r.nudgedWith(run, 1)
		}
		r.quiet()
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	t.Run("FX-3_a_standing_base_hold_is_never_folded_into", func(t *testing.T) {
		r := sharedRig(t, &fakeFailLog{log: holdLog}, 4)
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
		base := r.ciHoldOnBuild()
		r.holdTestOf(holdTest)
		for i, run := range runs {
			r.reportRed(run, 50+i, checkBuild)
		}
		r.holdParked(runs...)
		hs := r.holds()
		if len(hs) != 1 || hs[0].ID != base.ID || hs[0].Reason != CIFixTitle+baseMain+": "+checkBuild || len(hs[0].PRs) != 0 {
			t.Errorf("holds = %+v, want the base hold %s untouched", hs, base.ID)
		}
		if got := r.events("f1", model.EventSharedRedOpened); len(got) != 0 {
			t.Errorf("shared_red_opened = %v, want none", got)
		}
	})
}
