package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
)

// liftedAt is the hold_lifted detail of ci hold id lifted by a green base head sha.
func liftedAt(id, sha string) string {
	return string(model.HoldCI) + " hold " + id + " lifted: " + baseMain + CIGreenNote + sha
}

// queuedFixHold sets a ci hold whose fix task f1 never starts: it waits on a canceled task.
func (r *mergeRig) queuedFixHold() model.Hold { return r.queuedFixHoldPR(0) }

// queuedFixHoldPR is queuedFixHold whose fix task f1 has PR pr, and with a second queued fix task d1.
func (r *mergeRig) queuedFixHoldPR(pr int) model.Hold {
	r.t.Helper()
	return r.queuedFixHoldScoped(pr, model.HoldScopeBase)
}

// queuedFixHoldScoped is queuedFixHoldPR whose hold has scope.
func (r *mergeRig) queuedFixHoldScoped(pr int, scope model.HoldScope) model.Hold {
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
		fix.Project, fix.Shape, fix.After, fix.PR = projAlpha, model.ShapePR, []model.TaskID{"a0"}, pr
		if err := tx.CreateTask(ctx, fix); err != nil {
			return err
		}
		if pr > 0 {
			dupe := ownerTask("d1")
			dupe.Project, dupe.Shape, dupe.After, dupe.Title = projAlpha, model.ShapePR, []model.TaskID{"a0"},
				CIFixTitle+baseMain+": other"
			if err := tx.CreateTask(ctx, dupe); err != nil {
				return err
			}
		}
		var err error
		id, err = tx.SetHold(ctx, model.Hold{Project: projAlpha, Kind: model.HoldCI, Reason: CIFixTitle + baseMain,
			FixTask: "f1", Scope: scope})
		return err
	})
	r.until(func() bool { _, ok := r.timers("f1")[TimerCIHold]; return ok })
	return model.Hold{ID: id, Project: projAlpha, Kind: model.HoldCI, FixTask: "f1", Scope: scope}
}

func (r *mergeRig) loggedN(line string, n int) func() bool {
	return func() bool { return strings.Count(r.logs.String(), line) >= n }
}

func TestCIHoldRecheck(t *testing.T) {
	parallel(t)
	t.Run("MG-8_red_then_green_on_the_timer_lifts_the_hold_and_cancels_the_queued_fix_task", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase(), greenBase()}}
		r.start()
		w1 := r.startOwner("w1")
		h := r.queuedFixHold()
		r.advance(CIHoldRecheck)
		r.until(r.loggedN(CIHoldStaysLog, 1))
		if hs := r.holds(); len(hs) != 1 {
			t.Fatalf("holds = %+v, want the hold kept on a red base", hs)
		}
		r.advance(CIHoldRecheck)
		r.until(func() bool { return len(r.holds()) == 0 })
		r.until(r.taskIn("f1", model.TaskCanceled))
		r.onLoopUntil(func() bool { return !r.s.ciReading[h.ID] })
		if diff := cmp.Diff([]string{liftedAt(h.ID, greenSHA)}, r.events("f1", model.EventHoldLifted)); diff != "" {
			t.Errorf("hold_lifted (-want +got):\n%s", diff)
		}
		if got, want := r.lastDetail("f1"), liftedAt(h.ID, greenSHA)+FixNotNeeded; got != want {
			t.Errorf("fix detail = %q, want %q", got, want)
		}
		fixed := func() int {
			return strings.Count(strings.Join(r.events(w1.TaskID, model.EventWorkerNudged), "\n"), string(prompt.NudgeCIFixed))
		}
		r.until(func() bool { return fixed() > 0 })
		r.quiet()
		if got := fixed(); got != 1 {
			t.Errorf("ci-fixed nudges of w1 = %d, want 1", got)
		}
	})

	t.Run("MG-8_a_hold_lifted_by_hand_disarms_its_timer", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = base
		r.start()
		h := r.queuedFixHold()
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, h.ID) })
		r.advance(CIHoldRecheck)
		r.until(func() bool { _, ok := r.timers("f1")[TimerCIHold]; return !ok })
		r.until(r.loggedN(BaseWatchDoneLog, 1))
		base.mu.Lock()
		defer base.mu.Unlock()
		if base.reads != 1 {
			t.Errorf("base reads = %d, want only the base watch's (MG-24), none for the hold that is gone", base.reads)
		}
	})
	t.Run("MG-8_a_green_base_before_a_held_merge_lifts_the_hold_keeps_the_running_fix_in_the_lane_and_nudges_the_others", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase(), greenBase()}}
		r.start()
		w1 := r.startOwner("w1")
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 {
			t.Fatalf("holds = %+v, want one ci hold", hs)
		}
		fix := hs[0].FixTask
		r.until(r.runIn(RunID(fix, 1), model.RunWorking))
		r.goMerge("a2")
		r.until(r.taskIn("a2", model.TaskDone))
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.holds(); len(got) != 0 {
			t.Errorf("holds = %+v, want none", got)
		}
		if diff := cmp.Diff([]string{liftedAt(hs[0].ID, greenSHA)}, r.events(fix, model.EventHoldLifted)); diff != "" {
			t.Errorf("hold_lifted (-want +got):\n%s", diff)
		}
		r.until(func() bool { return len(r.events(w1.TaskID, model.EventWorkerNudged)) > 0 })
		if diff := cmp.Diff([]string{string(prompt.NudgeCIFixed)}, r.events(w1.TaskID, model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges of the other run (-want +got):\n%s", diff)
		}
		r.until(func() bool { return len(r.events(fix, model.EventWorkerNudged)) > 0 })
		if diff := cmp.Diff([]string{string(prompt.NudgeCIGreen)}, r.events(fix, model.EventWorkerNudged)); diff != "" {
			t.Errorf("nudges of the fix task (-want +got), want only nudge-ci-green (MG-35):\n%s", diff)
		}
		if !r.task(fix).FixLane {
			t.Errorf("fix task %s FixLane = false after the lift, want the lane kept", fix)
		}
		if got := r.task(fix).State; got != model.TaskRunning {
			t.Errorf("fix task = %s, want the running fix task left running", got)
		}
	})

	t.Run("MG-8_a_cancelled_skipped_or_superseded_run_opens_no_hold", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{{SHA: greenSHA, Checks: []forge.Check{
			{Name: checkBuild, State: forge.CheckFailure, UpdatedAt: at},
			{Name: checkBuild, State: forge.CheckSuccess, UpdatedAt: at.Add(time.Minute)},
			{Name: "lint", State: forge.CheckCancelled, UpdatedAt: at},
			{Name: "docs", State: forge.CheckSkipped, UpdatedAt: at},
		}}}}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
	})

	for _, tc := range []struct {
		name string
		// unread makes the base unreadable once the hold stands.
		unread bool
	}{
		{name: "MG-8_a_fix_task_cancelled_while_the_base_is_red_opens_a_question"},
		{name: "MG-8_a_fix_task_cancelled_while_the_base_is_unreadable_opens_a_question", unread: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			svc := r.withOwner()
			base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
			r.baseCI = base
			r.start()
			r.ready("a1", prNumber)
			r.goMerge("a1")
			r.until(r.hasEvent("a1", model.EventMergeHeld))
			fix := r.holds()[0].FixTask
			r.until(r.runIn(RunID(fix, 1), model.RunWorking))
			if tc.unread {
				base.fail(errors.New("forge down"))
			}
			if err := svc.Cancel(t.Context(), fix, "", "not now"); err != nil {
				t.Fatal(err)
			}
			var q model.OwnerQuestion
			r.until(func() bool {
				var err error
				q, err = r.st.OpenTaskQuestion(t.Context(), fix)
				return err == nil
			})
			labels := []string{}
			for _, o := range q.Options {
				labels = append(labels, o.Label)
			}
			if diff := cmp.Diff([]string{owner.StuckKeepCIHold, owner.StuckLiftCIHold}, labels); q.Kind != model.QuestionStuck ||
				diff != "" {
				t.Errorf("question %+v, options (-want +got):\n%s", q, diff)
			}
			if hs := r.holds(); len(hs) != 1 {
				t.Errorf("holds = %+v, want the hold kept", hs)
			}
		})
	}
	t.Run("MG-8_a_fix_task_cancelled_on_a_green_base_lifts_the_hold", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase(), greenBase()}}
		r.start()
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		h := r.holds()[0]
		r.until(r.runIn(RunID(h.FixTask, 1), model.RunWorking))
		if err := r.owner().Cancel(t.Context(), h.FixTask, "", "main is green"); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{liftedAt(h.ID, greenSHA)}, r.events(h.FixTask, model.EventHoldLifted)); diff != "" {
			t.Errorf("hold_lifted (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-8_an_unreadable_base_CI_under_a_ci_hold_goes_to_the_owner", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		ci := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = ci
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		h := r.holds()[0]
		ci.fail(errBaseCI)
		r.goMerge("a2")
		r.until(r.taskIn("a2", model.TaskNeedsOwner))
		if got := r.lastDetail("a2"); !strings.Contains(got, errBaseCI.Error()) {
			t.Errorf("task detail = %q, want the cause", got)
		}
		unread := func() int {
			n := 0
			for _, note := range r.nt.sent() {
				if strings.Contains(note.Text, "merge stop "+h.ID+" of "+string(model.HoldCI)) {
					n++
				}
			}
			return n
		}
		// A recheck logs before it sends the note off the loop, so wait for both.
		for _, logged := range []int{1, 2} {
			r.advance(CIHoldRecheck)
			r.until(r.loggedN(CIUnreadLog, logged))
			r.noBackground()
		}
		if n := unread(); n != 1 {
			t.Errorf("notes on the hold = %d, want one per hold", n)
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})
}

func TestBaseVerdict(t *testing.T) {
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	later := at.Add(time.Minute)
	check := func(name string, st forge.CheckState, when time.Time) forge.Check {
		return forge.Check{Name: name, State: st, UpdatedAt: when}
	}
	for _, tc := range []struct {
		name   string
		checks []forge.Check
		want   ciVerdict
		red    []string
	}{
		{"MG-8_a_failed_check_is_red", []forge.Check{check("a", forge.CheckFailure, at), check("b", forge.CheckSuccess, at)},
			ciRed, []string{"a"}},
		{"MG-8_a_newer_success_supersedes_a_failure", []forge.Check{check("a", forge.CheckFailure, at),
			check("a", forge.CheckSuccess, later)}, ciGreen, nil},
		{"MG-8_a_newer_failure_beats_an_older_success", []forge.Check{check("a", forge.CheckSuccess, at),
			check("a", forge.CheckFailure, later)}, ciRed, []string{"a"}},
		{"MG-8_a_cancelled_run_over_a_failure_is_not_red", []forge.Check{check("a", forge.CheckFailure, at),
			check("a", forge.CheckCancelled, later)}, ciUnsettled, nil},
		{"MG-8_a_pending_rerun_keeps_the_failure", []forge.Check{check("a", forge.CheckFailure, at),
			check("a", forge.CheckPending, later)}, ciRed, []string{"a"}},
		{"MG-8_a_pending_check_is_unsettled", []forge.Check{check("a", forge.CheckSuccess, at),
			check("b", forge.CheckPending, time.Time{})}, ciUnsettled, nil},
		{"MG-8_skipped_beside_a_success_is_green", []forge.Check{check("a", forge.CheckSuccess, at),
			check("b", forge.CheckSkipped, at)}, ciGreen, nil},
		{"MG-8_only_skipped_is_unsettled", []forge.Check{check("b", forge.CheckSkipped, at)}, ciUnsettled, nil},
		{"MG-8_no_checks_is_unsettled", nil, ciUnsettled, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, red := baseVerdict(tc.checks)
			slices.Sort(red)
			if got != tc.want || !slices.Equal(red, tc.red) {
				t.Errorf("baseVerdict = %v %v, want %v %v", got, red, tc.want, tc.red)
			}
		})
	}
}

// Each read of the open tasks a ci hold's lift makes is failed here, so no run's coverage of it hangs on timing.
func TestCIFixedNudgeUnreadableTasks(t *testing.T) {
	parallel(t)
	const openTasksQuery = "FROM tasks WHERE state NOT IN"
	for _, tc := range []struct {
		name string
		step func(r *mergeRig, ctx context.Context, h model.Hold) error
		// skip is the open-task reads that succeed: a lift first looks for the hold's duplicate fix tasks.
		skip int
		// lifts reports that the hold is lifted before the read fails.
		lifts bool
	}{
		{name: "MG-8_a_lift_that_cannot_read_the_live_workers_stays_lifted_and_fails", skip: 1, lifts: true,
			step: func(r *mergeRig, ctx context.Context, h model.Hold) error {
				lifted, err := r.s.liftBecause(ctx, r.alpha(), h, "green")
				if !lifted {
					r.t.Error("liftBecause = false, want the hold reported lifted")
				}
				return err
			}},
		{name: "MG-8_unreadable_open_tasks_nudge_no_worker",
			step: func(r *mergeRig, ctx context.Context, h model.Hold) error {
				sent, lost, err := r.s.nudgeCIFixed(ctx, r.alpha(), h.FixTask)
				if len(sent) != 0 || len(lost) != 0 {
					r.t.Errorf("nudgeCIFixed = %q, %q, want no nudge sent or lost", sent, lost)
				}
				return err
			}},
		{name: "MG-8_unreadable_open_tasks_are_an_error_not_no_live_worker",
			step: func(r *mergeRig, ctx context.Context, h model.Hold) error {
				runs, err := r.s.liveRuns(ctx, projAlpha, h.FixTask)
				if len(runs) != 0 {
					r.t.Errorf("liveRuns = %+v, want none", runs)
				}
				return err
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			q := &queryFault{}
			r.storeOpts = append(r.storeOpts, store.WithReadHook(q.read))
			r.reopen()
			r.unchecked.Store(true)
			r.start()
			w1 := r.startOwner("w1")
			h := r.queuedFixHold()
			err := r.failedOn(q, openTasksQuery, tc.skip, func(ctx context.Context) error { return tc.step(r, ctx, h) })
			if want := readOpenTasks; !errors.Is(err, errStoreFault) || !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want the store fault with %q", err, want)
			}
			if got := r.events(w1.TaskID, model.EventWorkerNudged); len(got) != 0 {
				t.Errorf("nudges of w1 = %q, want none", got)
			}
			if got := len(r.holds()) == 0; got != tc.lifts {
				t.Errorf("hold lifted = %t, want %t", got, tc.lifts)
			}
		})
	}
}
