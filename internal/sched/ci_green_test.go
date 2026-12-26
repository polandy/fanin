package sched

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

const (
	fixPR    = 77
	olderSHA = "old000"
	// missingTask is a task id the store does not have.
	missingTask model.TaskID = "nope"
)

// greenEnded is a green base head sha whose check ended at at.
func greenEnded(sha string, at time.Time) forge.BranchHead {
	return forge.BranchHead{SHA: sha, Checks: []forge.Check{{Name: checkBuild, State: forge.CheckSuccess, UpdatedAt: at}}}
}

// fixQuestions counts the open questions of task id.
func (r *mergeRig) fixQuestions(id model.TaskID) int {
	r.t.Helper()
	qs, err := r.st.TaskQuestions(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, q := range qs {
		if q.AnsweredAt.IsZero() {
			n++
		}
	}
	return n
}

// ciHoldArmed waits until the ci hold timer of fix task f1 is armed.
func (r *mergeRig) ciHoldArmed() {
	r.t.Helper()
	r.until(func() bool { _, ok := r.timers("f1")[TimerCIHold]; return ok })
}

// withFixPR gives the fix task f1 the open PR fixPR.
func (r *mergeRig) withFixPR() {
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.SetTaskPR(ctx, "f1", fixPR) })
}

func TestCIFixNothingOnGreen(t *testing.T) {
	parallel(t)
	t.Run("MG-35_a_fix_task_that_reports_nothing_on_a_green_newer_head_ends_done_and_lifts_the_hold", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.start()
		run := r.fixHoldRunning()
		h := r.holds()[0]
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskDone))
		if got, want := r.lastDetail("f1"), CIRedGoneDetail+textNoDefect; got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want the hold lifted", hs)
		}
		if diff := cmp.Diff([]string{liftedAt(h.ID, greenSHA)}, r.events("f1", model.EventHoldLifted)); diff != "" {
			t.Errorf("hold_lifted (-want +got):\n%s", diff)
		}
		if n := r.fixQuestions("f1"); n != 0 {
			t.Errorf("open questions of f1 = %d, want none", n)
		}
	})

	t.Run("MG-35_a_fix_task_with_an_open_PR_ends_done_and_both_events_name_the_PR", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.start()
		run := r.fixHoldRunning()
		r.withFixPR()
		h := r.holds()[0]
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskDone))
		note := "; fix task f1 keeps PR #77 open"
		if got, want := r.lastDetail("f1"), CIRedGoneDetail+textNoDefect+note; got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if diff := cmp.Diff([]string{liftedAt(h.ID, greenSHA) + note}, r.events("f1", model.EventHoldLifted)); diff != "" {
			t.Errorf("hold_lifted (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-35_a_fix_task_that_reports_nothing_while_the_base_is_still_red_asks_once_and_keeps_the_hold", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		run := r.fixHoldRunning()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskNeedsOwner))
		r.until(func() bool { return r.fixQuestions("f1") > 0 })
		if got, want := r.lastDetail("f1"), CIFixNothingDetail+textNoDefect; got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept on a red base", hs)
		}
	})

	t.Run("MG-35_a_green_read_of_a_head_older_than_the_red_keeps_the_hold_and_asks_the_owner", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenEnded(olderSHA, r.clk.Now().Add(-time.Hour))}}
		r.start()
		run := r.fixHoldRunning()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskNeedsOwner))
		r.until(r.logged(CIOlderGreenLog))
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept on an older green head", hs)
		}
	})

	t.Run("MG-35_an_unreadable_base_is_no_verdict_the_hold_stays_and_the_owner_is_asked", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.baseCI = &fakeBaseCI{err: errBaseCI}
		r.start()
		run := r.fixHoldRunning()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskNeedsOwner))
		if got := r.lastDetail("f1"); !strings.HasPrefix(got, CIFixNothingDetail+textNoDefect+"; CI of "+baseMain+
			" unreadable: ") {
			t.Errorf("task detail = %q, want the unreadable base named", got)
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
	})
}

func TestCIHoldGreenTellsFix(t *testing.T) {
	parallel(t)
	t.Run("MG-35_a_green_newer_head_on_the_timer_ends_a_fix_task_parked_on_nothing_and_closes_its_questions", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = base
		r.start()
		run := r.fixHoldRunning()
		r.withFixPR()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskNeedsOwner))
		r.until(func() bool { return r.fixQuestions("f1") > 0 })
		base.set(greenBase())
		r.advance(CIHoldRecheck)
		r.until(r.taskIn("f1", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want the hold lifted", hs)
		}
		if got, want := r.lastDetail("f1"), CIRedGoneDetail+textNoDefect+"; fix task f1 keeps PR #77 open"; got != want {
			t.Errorf("task detail = %q, want %q", got, want)
		}
		r.until(func() bool { return r.fixQuestions("f1") == 0 })
	})

	t.Run("MG-35_a_green_newer_head_on_the_timer_nudges_the_live_fix_task", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = base
		r.start()
		run := r.fixHoldRunning()
		r.ciHoldArmed()
		base.set(greenBase())
		r.advance(CIHoldRecheck)
		r.until(func() bool { return len(r.holds()) == 0 })
		nudged := func() bool {
			return strings.Contains(strings.Join(r.events("f1", model.EventWorkerNudged), "\n"), string(prompt.NudgeCIGreen))
		}
		r.until(nudged)
		if got := r.task("f1").State; got != model.TaskRunning {
			t.Errorf("fix task state = %s, want it still running", got)
		}
		sent := r.rt.sent(run.Worker.Agent)
		if len(sent) == 0 || !strings.Contains(sent[len(sent)-1], "green again on a newer head without your fix") {
			t.Errorf("prompts to the fix worker = %q, want nudge-ci-green", sent)
		}
	})

	t.Run("MG-35_a_green_read_of_an_older_head_on_the_timer_keeps_the_hold", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = base
		r.start()
		r.fixHoldRunning()
		r.ciHoldArmed()
		base.set(greenEnded(olderSHA, r.clk.Now().Add(-time.Hour)))
		r.advance(CIHoldRecheck)
		r.until(r.logged(CIOlderGreenLog))
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
	})
}

func TestOlderGreen(t *testing.T) {
	opened := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	hold := model.Hold{BaseSHA: redSHA, CreatedAt: opened}
	for _, tc := range []struct {
		name string
		h    model.Hold
		head forge.BranchHead
		want bool
	}{
		{"MG-35_checks_ended_before_the_hold_on_another_head_are_older", hold, greenEnded(olderSHA, opened.Add(-time.Minute)), true},
		{"MG-35_checks_ended_after_the_hold_are_newer", hold, greenEnded(greenSHA, opened.Add(time.Minute)), false},
		{"MG-35_the_red_head_itself_is_never_older", hold, greenEnded(redSHA, opened.Add(-time.Minute)), false},
		{"MG-35_a_hold_without_a_red_head_proves_nothing", model.Hold{CreatedAt: opened}, greenEnded(olderSHA, opened.Add(-time.Minute)), false},
		{"MG-35_checks_without_a_time_prove_nothing", hold, greenBase(), false},
		{"MG-35_a_pending_check_counts_no_time", hold, forge.BranchHead{SHA: olderSHA, Checks: []forge.Check{
			{Name: checkBuild, State: forge.CheckSuccess, UpdatedAt: opened.Add(-time.Hour)},
			{Name: verifyLint, State: forge.CheckPending, UpdatedAt: opened.Add(time.Hour)}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := olderGreen(tc.h, tc.head); got != tc.want {
				t.Errorf("olderGreen = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEndParkedFix(t *testing.T) {
	parallel(t)
	t.Run("MG-35_a_fix_task_no_longer_waiting_on_the_owner_is_left_alone", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.fixHoldRunning()
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.endParkedFix(ctx, alphaProject(t, r.cfg), run) })
		if err != nil {
			t.Fatal(err)
		}
		if got := r.task("f1").State; got != model.TaskRunning {
			t.Errorf("fix task state = %s, want running", got)
		}
	})

	t.Run("MG-35_a_parked_fix_task_whose_run_already_ended_is_set_done", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		run := r.fixHoldRunning()
		r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
		r.until(r.taskIn("f1", model.TaskNeedsOwner))
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunCanceled, "pane gone")
		})
		var err error
		r.onLoop(func(ctx context.Context) { err = r.s.endParkedFix(ctx, alphaProject(t, r.cfg), run) })
		if err != nil {
			t.Fatal(err)
		}
		if got := r.task("f1").State; got != model.TaskDone {
			t.Errorf("fix task state = %s, want done", got)
		}
	})

	t.Run("MG-35_an_unreadable_fix_task_is_an_error", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		var err error
		r.onLoop(func(ctx context.Context) {
			err = r.s.endParkedFix(ctx, alphaProject(t, r.cfg), model.Run{ID: "x-1", TaskID: "x"})
		})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want ErrNotFound", err)
		}
	})
}

func TestCIGreenEdges(t *testing.T) {
	parallel(t)
	t.Run("MG-35_a_failed_nudge_of_the_fix_task_is_logged_and_the_hold_still_lifts", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = base
		r.start()
		run := r.fixHoldRunning()
		r.ciHoldArmed()
		r.rt.mu.Lock()
		r.rt.promptErrs = map[string]error{run.Worker.Agent: errors.New("pane gone")}
		r.rt.mu.Unlock()
		base.set(greenBase())
		r.advance(CIHoldRecheck)
		r.until(r.logged(CIFixNudgeLostLog))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want the hold lifted", hs)
		}
	})

	t.Run("MG-35_a_branches_hold_or_a_hold_already_gone_is_not_lifted_by_green", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		r.fixHoldRunning()
		p := alphaProject(t, r.cfg)
		for _, h := range []model.Hold{
			{ID: "x", Project: projAlpha, Kind: model.HoldCI, FixTask: "f1", Scope: model.HoldScopeBranches},
			{ID: "lifted", Project: projAlpha, Kind: model.HoldCI, FixTask: "f1"},
		} {
			lifted, err := r.s.liftGreen(t.Context(), p, h, greenBase())
			if err != nil || lifted {
				t.Errorf("liftGreen(%s) = %v, %v; want false, nil", h.ID, lifted, err)
			}
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
	})

	t.Run("MG-35_a_run_that_is_no_longer_reported_is_left_alone", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		run := r.fixHoldRunning()
		var err error
		r.onLoop(func(ctx context.Context) {
			err = r.s.fixNothingEnd(ctx, alphaProject(t, r.cfg), run, textNoDefect, nil)
		})
		if err != nil {
			t.Fatal(err)
		}
		if got := r.task("f1").State; got != model.TaskRunning {
			t.Errorf("fix task state = %s, want running", got)
		}
	})

	t.Run("MG-35_an_unreadable_fix_task_is_an_error_never_a_verdict", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		p := alphaProject(t, r.cfg)
		h := model.Hold{ID: "x", Project: projAlpha, Kind: model.HoldCI, FixTask: missingTask}
		if _, err := r.s.withFixPR(t.Context(), h, textNoDefect); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("withFixPR err = %v, want ErrNotFound", err)
		}
		if err := r.s.tellFixGreen(t.Context(), p, h); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("tellFixGreen err = %v, want ErrNotFound", err)
		}
		if _, err := r.s.redGoneDetail(t.Context(), missingTask, textNoDefect); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("redGoneDetail err = %v, want ErrNotFound", err)
		}
		var err error
		r.onLoop(func(ctx context.Context) {
			err = r.s.fixNothingEnd(ctx, p, model.Run{ID: "x-1", TaskID: missingTask}, textNoDefect, nil)
		})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("fixNothingEnd err = %v, want ErrNotFound", err)
		}
	})

	t.Run("MG-35_a_finished_fix_task_adds_no_PR_to_the_lift_cause", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.start()
		r.fixHoldRunning()
		r.withFixPR()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "f1", model.TaskCanceled, textNoDefect)
		})
		h := model.Hold{ID: "x", Project: projAlpha, Kind: model.HoldCI, FixTask: "f1"}
		if got, err := r.s.withFixPR(t.Context(), h, textNoDefect); err != nil || got != textNoDefect {
			t.Errorf("withFixPR = %q, %v; want %q", got, err, textNoDefect)
		}
	})
}
