package sched

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

const (
	// checkLint is a check the base passes, so a PR red on it is red on its own.
	checkLint = "lint"
	// holdFixPR is the PR of the hold's fix task f1.
	holdFixPR = 90
	// holdTest is the go test the digest of holdLog names; ownLog names another one.
	holdTest = "example.com/p.TestA"
	ownLog   = "--- FAIL: TestB (0.00s)\nFAIL\texample.com/p\t0.1s\n"
	holdLog  = "--- FAIL: TestA (0.00s)\nFAIL\texample.com/p\t0.1s\n"
)

// holdPR is PR n on a branch of its own with the review ready and build green, or red on each of red.
func holdPR(n int, red ...string) forge.PR {
	pr := greenPR()
	pr.Number, pr.HeadBranch, pr.HeadSHA = n, fmt.Sprintf("feat/hold-%d", n), fmt.Sprintf("head%d", n)
	state := forge.CheckSuccess
	if len(red) > 0 {
		state = forge.CheckFailure
	}
	pr.Checks = []forge.Check{{Name: checkBuild, State: state, UpdatedAt: epoch}, pr.Checks[1]}
	for _, c := range red {
		if c != checkBuild {
			pr.Checks = append(pr.Checks, forge.Check{Name: c, State: forge.CheckFailure, UpdatedAt: epoch})
		}
	}
	return pr
}

// caughtUpPR is holdPR n green on the new head the lift's catch-up of the base pushes (SCENARIOS GH-50, GH-83).
func caughtUpPR(n int) forge.PR {
	pr := holdPR(n)
	pr.HeadSHA += "-caught-up"
	return pr
}

// holdRig is a merge rig whose PR tasks may each hold an active PR, with max_parked_prs 2.
func holdRig(t *testing.T) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].MaxActivePRs = 4
	cfg.Projects[0].MaxParkedPRs = 2
	return prRig(t, cfg)
}

// ciHoldOnBuild sets the ci hold a red build on the base opens, with fix task f1 holding holdFixPR; f1 never
// starts, as it waits on a canceled task.
func (r *mergeRig) ciHoldOnBuild() model.Hold {
	r.t.Helper()
	var id string
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		gone := ownerTask("a0")
		gone.Project, gone.Shape = projAlpha, model.ShapePR
		if err := tx.CreateTask(ctx, gone); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "a0", model.TaskCanceled, "gone"); err != nil {
			return err
		}
		fix := ownerTask("f1")
		fix.Project, fix.Shape, fix.After, fix.PR = projAlpha, model.ShapePR, []model.TaskID{"a0"}, holdFixPR
		if err := tx.CreateTask(ctx, fix); err != nil {
			return err
		}
		var err error
		id, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI,
			Reason: CIFixTitle + baseMain + ": " + checkBuild, FixTask: "f1"})
		return err
	})
	r.until(func() bool { _, ok := r.timers("f1")[TimerCIHold]; return ok })
	return model.Hold{ID: id, Project: projAlpha, Kind: model.HoldCI, FixTask: "f1"}
}

// holdTestOf records test as one the hold's cause names.
func (r *mergeRig) holdTestOf(test string) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		return tx.AddSuspectTest(ctx, model.SuspectTest{Project: projAlpha, Test: test, TaskID: "a0", FixTask: "f1"})
	})
}

// reportRed reports PR n of run, red on red, and waits for its red verdict.
func (r *mergeRig) reportRed(run model.Run, n int, red ...string) {
	r.t.Helper()
	r.f.answerFor(holdPR(n, red...))
	r.report(run, model.Result{Kind: model.ResultDonePR, PR: n})
	r.until(r.hasEvent(run.TaskID, model.EventGateVerdict))
}

// holdParked asserts that the task of each run is paused with a suspect wait, without a nudge or a fix round.
func (r *mergeRig) holdParked(runs ...model.Run) {
	r.t.Helper()
	for _, run := range runs {
		r.until(r.taskIn(run.TaskID, model.TaskPaused))
		waits, err := r.st.TaskSuspectWaits(r.t.Context(), run.TaskID)
		if err != nil || len(waits) == 0 {
			r.t.Errorf("suspect waits of %s = %v (%v), want one", run.TaskID, waits, err)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			r.t.Errorf("nudges of %s = %q, want none", run.TaskID, got)
		}
		if got := r.run(run.ID).Budget.FixRounds; got != 0 {
			r.t.Errorf("fix rounds of %s = %d, want 0", run.TaskID, got)
		}
		if got := r.events(run.TaskID, model.EventWorkerNudged); len(got) != 0 {
			r.t.Errorf("worker_nudged of %s = %v, want none", run.TaskID, got)
		}
	}
}

// admitted reports, on the loop, whether a new ordinary task passes the project's PR limits.
func (r *mergeRig) admitted(id model.TaskID) model.Admission {
	r.t.Helper()
	var adm model.Admission
	r.onLoop(func(ctx context.Context) {
		var err error
		task := ownerTask(id)
		task.Project, task.Shape = projAlpha, model.ShapePR
		if adm, err = r.s.admit(ctx, r.alpha(), task); err != nil {
			r.t.Errorf("admit %s: %v", id, err)
		}
	})
	return adm
}

func TestHoldPark(t *testing.T) {
	parallel(t)
	t.Run("GH-49_prs_red_only_on_the_hold_park_without_budget_and_below_the_ceiling", func(t *testing.T) {
		r := holdRig(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.failLog = &fakeFailLog{log: ownLog}
		r.start()
		runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", ""), r.startPR("a3", "")}
		r.ciHoldOnBuild()
		for i, run := range runs {
			r.reportRed(run, 50+i, checkBuild)
		}
		r.holdParked(runs...)
		if adm := r.admitted("n1"); !adm.Admit {
			t.Errorf("CH-38 admission of a new task = %+v (%s), want admitted with three PRs waiting on the hold",
				adm, adm.Reason())
		}
		r.quiet()
		if got := r.parkedQuestions(); len(got) != 0 {
			t.Errorf("parked questions = %+v, want none", got)
		}
		r.addTask(ownerTask("n1"))
		for i := range runs {
			r.f.answerFor(caughtUpPR(50 + i))
		}
		r.advance(CIHoldRecheck)
		r.until(func() bool { return len(r.holds()) == 0 })
		r.until(r.runIn(RunID("n1", 1), model.RunWorking))
		for _, run := range runs {
			r.until(r.taskIn(run.TaskID, model.TaskDone))
		}
	})

	t.Run("GH-49_a_pr_red_on_the_hold_and_on_another_check_takes_the_fix_round", func(t *testing.T) {
		r := holdRig(t)
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.f.answerFor(holdPR(50, checkBuild, checkLint))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.nudgedWith(run, 1)
		r.until(r.taskIn("a1", model.TaskRunning))
		if got := r.run(run.ID).Budget.FixRounds; got != 1 {
			t.Errorf("fix rounds = %d, want 1", got)
		}
		if waits, err := r.st.TaskSuspectWaits(t.Context(), "a1"); err != nil || len(waits) != 0 {
			t.Errorf("suspect waits = %v (%v), want none", waits, err)
		}
	})

	t.Run("GH-49_a_pr_naming_a_test_the_hold_does_not_name_takes_the_fix_round", func(t *testing.T) {
		r := holdRig(t)
		r.failLog = &fakeFailLog{log: ownLog}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.holdTestOf(holdTest)
		r.f.answerFor(holdPR(50, checkBuild))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.nudgedWith(run, 1)
		r.until(r.taskIn("a1", model.TaskRunning))
		if got := r.run(run.ID).Budget.FixRounds; got != 1 {
			t.Errorf("fix rounds = %d, want 1", got)
		}
	})

	t.Run("GH-49_a_pr_naming_only_the_hold_tests_parks", func(t *testing.T) {
		r := holdRig(t)
		r.failLog = &fakeFailLog{log: holdLog}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.holdTestOf(holdTest)
		r.reportRed(run, 50, checkBuild)
		r.holdParked(run)
	})

	t.Run("GH-49_an_unreadable_failed_log_names_no_own_test_and_parks", func(t *testing.T) {
		r := holdRig(t)
		r.failLog = &fakeFailLog{err: errors.New("log gone")}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.holdTestOf(holdTest)
		r.reportRed(run, 50, checkBuild)
		r.holdParked(run)
	})

	t.Run("GH-49_a_hold_set_by_hand_names_no_check_and_the_pr_takes_the_fix_round", func(t *testing.T) {
		r := holdRig(t)
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.sqlOnLoop(`UPDATE holds SET reason = 'main is red'`)
		r.f.answerFor(holdPR(50, checkBuild))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.nudgedWith(run, 1)
		if waits, err := r.st.TaskSuspectWaits(t.Context(), "a1"); err != nil || len(waits) != 0 {
			t.Errorf("suspect waits = %v (%v), want none", waits, err)
		}
	})

	t.Run("GH-49_an_unwritable_wait_fails_the_step_and_parks_nothing", func(t *testing.T) {
		r := holdRig(t)
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.fault("suspect_waits", "INSERT")
		r.f.answerFor(holdPR(50, checkBuild))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.until(r.logged(stepFailed))
		if got := r.task("a1").State; got == model.TaskPaused {
			t.Errorf("a1 = %s, want not paused while the wait is unwritable", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 0 {
			t.Errorf("nudges = %q, want none", got)
		}
	})

	t.Run("GH-49_an_unwritable_suspect_test_fails_the_step_and_parks_nothing", func(t *testing.T) {
		r := holdRig(t)
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.fault("suspect_tests", "INSERT")
		r.f.answerFor(holdPR(50, checkBuild))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.until(r.logged(stepFailed))
		if waits, err := r.st.TaskSuspectWaits(t.Context(), "a1"); err != nil || len(waits) != 0 {
			t.Errorf("suspect waits = %v (%v), want none", waits, err)
		}
	})

	t.Run("GH-50_an_unwritable_task_state_on_the_lift_fails_the_step_and_keeps_the_park", func(t *testing.T) {
		r := holdRig(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.ciFixes = &fakeCIFixes{merged: map[int]bool{holdFixPR: true}}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.reportRed(run, 50, checkBuild)
		r.holdParked(run)
		r.fault("tasks", "UPDATE")
		r.clk.Advance(CIHoldRecheck)
		r.until(r.logged(stepFailed))
		if got := r.task("a1").State; got != model.TaskPaused {
			t.Errorf("a1 = %s, want paused while its state is unwritable", got)
		}
	})

	t.Run("GH-49_unreadable_hold_tests_fail_the_step_and_park_nothing", func(t *testing.T) {
		r := holdRig(t)
		r.failLog = &fakeFailLog{log: holdLog}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.sqlOnLoop(`ALTER TABLE suspect_tests RENAME TO suspect_tests_gone`)
		r.f.answerFor(holdPR(50, checkBuild))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 50})
		r.until(r.logged(stepFailed))
		if got := r.task("a1").State; got == model.TaskPaused {
			t.Errorf("a1 = %s, want not paused while the hold's tests are unreadable", got)
		}
	})

	t.Run("GH-50_unreadable_fix_keys_fail_the_step_and_keep_the_park", func(t *testing.T) {
		r := holdRig(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.reportRed(run, 50, checkBuild)
		r.holdParked(run)
		r.sqlOnLoop(`ALTER TABLE suspect_tests RENAME TO suspect_tests_gone`)
		r.clk.Advance(CIHoldRecheck)
		r.until(r.logged(stepFailed))
		if got := r.task("a1").State; got != model.TaskPaused {
			t.Errorf("a1 = %s, want paused while the fix keys are unreadable", got)
		}
	})

	t.Run("GH-50_an_unwritable_resume_fails_the_step_and_keeps_the_park", func(t *testing.T) {
		r := holdRig(t)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.start()
		run := r.startPR("a1", "")
		r.ciHoldOnBuild()
		r.reportRed(run, 50, checkBuild)
		r.holdParked(run)
		r.fault("suspect_waits", "DELETE")
		r.advance(CIHoldRecheck)
		r.until(r.logged(stepFailed))
		if got := r.task("a1").State; got != model.TaskPaused {
			t.Errorf("a1 = %s, want paused while the resume is unwritable", got)
		}
	})

	lifts := []struct {
		name    string
		fixDone bool
	}{
		{"fix_merge", true},
		{"green_base", false},
	}
	for _, tc := range lifts {
		t.Run("GH-50_the_lift_by_"+tc.name+"_gates_the_parked_prs_again_and_requeues_a_gone_worker", func(t *testing.T) {
			r := holdRig(t)
			base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
			r.baseCI = base
			r.ciFixes = &fakeCIFixes{merged: map[int]bool{holdFixPR: tc.fixDone}}
			r.start()
			runs := []model.Run{r.startPR("a1", ""), r.startPR("a2", "")}
			r.ciHoldOnBuild()
			for i, run := range runs {
				r.reportRed(run, 50+i, checkBuild)
			}
			r.holdParked(runs...)
			gone := runs[1]
			r.send(gone.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventGone})
			r.closeFeed(gone.Worker.Agent)
			// a2's head stays: a head read during its new run would count a moved one as that run's push.
			r.f.answerFor(caughtUpPR(50))
			base.set(greenBase())
			r.advance(CIHoldRecheck)
			r.until(func() bool { return len(r.holds()) == 0 })
			r.until(r.hasEvent("a1", model.EventGateRetried))
			r.until(r.taskIn("a1", model.TaskDone))
			if got := len(r.runs("a1")); got != 1 {
				t.Errorf("runs of a1 = %d, want its one run gated again", got)
			}
			r.until(r.runIn(RunID("a2", 2), model.RunWorking))
			if got := r.task("a2").State; got != model.TaskRunning {
				t.Errorf("a2 = %s, want running on a new run", got)
			}
		})
	}
}
