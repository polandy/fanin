package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// adoptedRig is a merge rig whose ci hold adopted the running task a1 with PR prNumber; base and fixes are its fakes.
func adoptedRig(t *testing.T) (r *mergeRig, base *fakeBaseCI, fixes *fakeCIFixes) {
	t.Helper()
	base = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
	fixes = &fakeCIFixes{fixes: map[int]bool{prNumber: true}}
	r = newMergeRig(t, mergeConfig())
	r.withOwner()
	r.baseCI, r.ciFixes = base, fixes
	r.start()
	r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
	r.goMerge("a2")
	r.until(r.hasEvent("a2", model.EventMergeHeld))
	r.fixIs("a1")
	r.holdArmed("a1")
	return r, base, fixes
}

// fixIs checks that the one ci hold names id as its fix task.
func (r *mergeRig) fixIs(id model.TaskID) {
	r.t.Helper()
	if hs := r.holds(); len(hs) != 1 || hs[0].FixTask != id {
		r.t.Fatalf("holds = %+v, want one ci hold on %s", hs, id)
	}
}

// holdArmed waits until the ci hold timer of fix task id is armed.
func (r *mergeRig) holdArmed(id model.TaskID) {
	r.t.Helper()
	r.until(func() bool { _, ok := r.timers(id)[TimerCIHold]; return ok })
}

// renewed waits until the hold left fix task old and returns the new one, checked to be the hold's own.
func (r *mergeRig) renewed(old model.TaskID) model.Task {
	r.t.Helper()
	r.until(func() bool { hs := r.holds(); return len(hs) == 1 && hs[0].FixTask != old })
	fix := r.task(r.holds()[0].FixTask)
	if !strings.HasPrefix(fix.Title, CIFixTitle) || !strings.Contains(fix.Title, checkBuild) || !fix.FixLane {
		r.t.Errorf("fix task = %+v, want a fix-lane ci fix of %s", fix, checkBuild)
	}
	r.holdArmed(fix.ID)
	return fix
}

// ciFixTasks are the tasks of alpha a ci hold created.
func (r *mergeRig) ciFixTasks() []model.TaskID {
	r.t.Helper()
	tasks, err := r.st.ProjectTasks(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	var ids []model.TaskID
	for _, t := range tasks {
		if t.FoundBy == model.FoundByCIMain {
			ids = append(ids, t.ID)
		}
	}
	return ids
}

// recheckHold moves the clock one re-read of the ci hold and waits until its n-th read left the hold standing.
func (r *mergeRig) recheckHold(n int) {
	r.t.Helper()
	r.advance(CIHoldRecheck)
	r.until(r.loggedN(CIHoldStaysLog, n))
}

func TestCIHoldRenewsItsFix(t *testing.T) {
	parallel(t)
	t.Run("MG-8_an_adopted_PR_that_turns_red_gives_the_hold_one_new_fix_task", func(t *testing.T) {
		r, _, fixes := adoptedRig(t)
		r.recheckHold(1)
		r.fixIs("a1")
		fixes.turnRed(prNumber)
		r.advance(CIHoldRecheck)
		fix := r.renewed("a1")
		if r.task("a1").State.Terminal() {
			t.Error("a1 ended, want the adopted task to go on")
		}
		r.until(r.runIn(RunID(fix.ID, 1), model.RunWorking))
		r.until(r.loggedN(CIHoldStaysLog, 2))
		r.recheckHold(3)
		r.fixIs(fix.ID)
		if got := r.ciFixTasks(); !slices.Equal(got, []model.TaskID{fix.ID}) {
			t.Errorf("ci fix tasks = %v, want only %s for the red head", got, fix.ID)
		}
	})

	t.Run("MG-8_a_failed_adopted_task_gives_the_hold_a_new_fix_task", func(t *testing.T) {
		r, _, _ := adoptedRig(t)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskFailed, "gone")
		})
		r.advance(CIHoldRecheck)
		r.renewed("a1")
	})

	t.Run("MG-8_a_cancelled_adopted_task_gives_the_hold_a_new_fix_task_and_no_question", func(t *testing.T) {
		r, _, _ := adoptedRig(t)
		if err := r.owner().Cancel(t.Context(), "a1", "", "not now"); err != nil {
			t.Fatal(err)
		}
		r.renewed("a1")
		r.noBackground()
		if n := r.fixQuestions("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want none", n)
		}
	})

	t.Run("MG-8_a_cancelled_adopted_task_on_an_unreadable_base_is_renewed_by_the_timer", func(t *testing.T) {
		r, base, _ := adoptedRig(t)
		base.fail(errBaseCI)
		if err := r.owner().Cancel(t.Context(), "a1", "", "not now"); err != nil {
			t.Fatal(err)
		}
		r.until(r.logged(CIUnreadLog))
		r.noBackground()
		r.fixIs("a1")
		if n := r.fixQuestions("a1"); n != 0 {
			t.Errorf("open questions of a1 = %d, want none: the timer reads the base again", n)
		}
		base.fail(nil)
		r.advance(CIHoldRecheck)
		r.renewed("a1")
	})

	t.Run("MG-8_an_unsettled_base_renews_nothing_until_it_is_red_again", func(t *testing.T) {
		r, base, fixes := adoptedRig(t)
		base.set(unsettledBase())
		fixes.turnRed(prNumber)
		r.recheckHold(1)
		r.fixIs("a1")
		red2 := redBase()
		red2.SHA = redSHA2
		base.set(red2)
		r.advance(CIHoldRecheck)
		fix := r.renewed("a1")
		if evs := r.eventsOf(fix.ID, model.EventFixOrigin); len(evs) != 1 || evs[0].Attrs[model.AttrHead] != redSHA2 {
			t.Errorf("fix_origin = %+v, want the red head %s", evs, redSHA2)
		}
	})

	t.Run("MG-8_a_merged_adopted_task_that_leaves_the_base_red_gets_a_new_hold_with_its_own_fix_task", func(t *testing.T) {
		r, base, _ := adoptedRig(t)
		r.goMerge("a1")
		red2 := redBase()
		red2.SHA = redSHA2
		base.set(red2)
		r.until(r.taskIn("a1", model.TaskDone))
		r.until(func() bool { hs := r.holds(); return len(hs) == 1 && hs[0].BaseSHA == redSHA2 })
		r.renewed("a1")
	})

	t.Run("MG-8_a_task_the_owner_named_as_the_fix_is_kept_when_its_PR_is_red", func(t *testing.T) {
		r, _, fixes := adoptedRig(t)
		if err := r.owner().SetCIHoldFix(t.Context(), r.holds()[0].ID, "a1"); err != nil {
			t.Fatal(err)
		}
		fixes.turnRed(prNumber)
		r.recheckHold(1)
		r.fixIs("a1")
	})

	t.Run("MG-8_a_red_head_whose_own_fix_task_was_cancelled_asks_the_owner_instead_of_a_second_one", func(t *testing.T) {
		r, _, fixes := adoptedRig(t)
		fixes.turnRed(prNumber)
		r.advance(CIHoldRecheck)
		fix := r.renewed("a1")
		r.until(r.runIn(RunID(fix.ID, 1), model.RunWorking))
		if err := r.owner().Cancel(t.Context(), fix.ID, "", "not now"); err != nil {
			t.Fatal(err)
		}
		r.until(func() bool { return r.fixQuestions(fix.ID) == 1 })
		r.fixIs(fix.ID)
		if got := r.ciFixTasks(); len(got) != 1 {
			t.Errorf("ci fix tasks = %v, want one per red head", got)
		}
	})

	t.Run("MG-8_an_unreadable_adopted_PR_keeps_the_hold_and_its_fix_task", func(t *testing.T) {
		r, _, fixes := adoptedRig(t)
		fixes.mu.Lock()
		fixes.err = errBaseCI
		fixes.mu.Unlock()
		r.advance(CIHoldRecheck)
		r.until(r.logged(CIUnreadLog))
		r.fixIs("a1")
	})
}

// adoptRunning opens a ci hold that adopts the running PR task f1.
func (r *mergeRig) adoptRunning() model.Run {
	r.t.Helper()
	run := r.startPR("f1", "")
	if _, err := r.s.setCIHold(r.t.Context(), alphaProject(r.t, r.cfg), []string{checkBuild}, redBase(), "f1",
		digest.Digest{}); err != nil {
		r.t.Fatal(err)
	}
	r.holdArmed("f1")
	return run
}

func TestAdoptedFixReportsNothing(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		base forge.BranchHead
		// renewed says the report itself renews the fix; else the timer does once the base is red again.
		renewed bool
	}{
		{"MG-8_an_adopted_task_that_reports_nothing_on_a_red_base_ends_done_and_is_replaced", redBase(), true},
		{"MG-8_an_adopted_task_that_reports_nothing_on_an_unsettled_base_is_replaced_on_the_next_red_read", unsettledBase(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := prRig(t, mergeConfig())
			r.withOwner()
			base := &fakeBaseCI{answers: []forge.BranchHead{tc.base}}
			r.baseCI = base
			r.start()
			run := r.adoptRunning()
			r.report(run, model.Result{Kind: model.ResultNothing, Text: textNoDefect})
			r.until(r.taskIn("f1", model.TaskDone))
			if got, want := r.lastDetail("f1"), IdleDetail+textNoDefect; got != want {
				t.Errorf("task detail = %q, want %q", got, want)
			}
			if !tc.renewed {
				r.fixIs("f1")
				base.set(redBase())
				r.advance(CIHoldRecheck)
			}
			r.renewed("f1")
			if n := r.fixQuestions("f1"); n != 0 {
				t.Errorf("open questions of f1 = %d, want none", n)
			}
		})
	}
}

// see SCENARIOS MG-8
func TestRenewCIFixFaults(t *testing.T) {
	parallel(t)
	// call renews the fix of the hold as a cancel does, off the loop.
	call := func(r *mergeRig, h model.Hold) (renewal, error, error) {
		return r.s.renewCIFix(r.t.Context(), alphaProject(r.t, r.cfg), h, true)
	}
	setup := func(t *testing.T) (*mergeRig, model.Hold) {
		r := prRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.adoptRunning()
		return r, r.holds()[0]
	}
	t.Run("MG-8_a_failed_write_changes_nothing_and_is_an_error", func(t *testing.T) {
		r, h := setup(t)
		r.fault("holds", "UPDATE")
		if out, readErr, err := call(r, h); out == renewDone || readErr != nil || err == nil {
			t.Errorf("renewCIFix = %v, %v, %v, want an error", out, readErr, err)
		}
		r.clearFault("holds", "UPDATE")
		r.fixIs("f1")
		if got := r.ciFixTasks(); len(got) != 0 {
			t.Errorf("ci fix tasks = %v, want none after the rollback", got)
		}
	})
	t.Run("MG-8_a_hold_lifted_meanwhile_gets_no_fix_task", func(t *testing.T) {
		r, h := setup(t)
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, h.ID) })
		if out, readErr, err := call(r, h); out != renewDone || readErr != nil || err != nil {
			t.Errorf("renewCIFix = %v, %v, %v, want done with nothing left to do", out, readErr, err)
		}
		if got := r.ciFixTasks(); len(got) != 0 {
			t.Errorf("ci fix tasks = %v, want none for a lifted hold", got)
		}
	})
	t.Run("MG-8_an_open_fix_task_of_the_same_red_head_is_taken_instead_of_a_second_one", func(t *testing.T) {
		r, h := setup(t)
		p := alphaProject(t, r.cfg)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := newCIFix(ctx, tx, p, CIFixTitle+baseMain+": "+checkBuild, digest.Digest{}, redBase())
			return err
		})
		want := r.ciFixTasks()
		if out, readErr, err := call(r, h); out != renewDone || readErr != nil || err != nil {
			t.Fatalf("renewCIFix = %v, %v, %v, want done", out, readErr, err)
		}
		r.fixIs(want[0])
		if got := r.ciFixTasks(); !slices.Equal(got, want) {
			t.Errorf("ci fix tasks = %v, want %v", got, want)
		}
	})
	t.Run("MG-8_a_red_head_whose_own_fix_task_ended_gets_no_second_one", func(t *testing.T) {
		r, h := setup(t)
		p := alphaProject(t, r.cfg)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			id, err := newCIFix(ctx, tx, p, CIFixTitle+baseMain, digest.Digest{}, redBase())
			if err != nil {
				return err
			}
			return tx.SetTaskState(ctx, id, model.TaskCanceled, "gone")
		})
		if out, readErr, err := call(r, h); out != renewNone || readErr != nil || err != nil {
			t.Errorf("renewCIFix = %v, %v, %v, want none, so the owner is asked", out, readErr, err)
		}
		r.fixIs("f1")
		if got := r.ciFixTasks(); len(got) != 1 {
			t.Errorf("ci fix tasks = %v, want no second one", got)
		}
	})
	for _, table := range []string{"tasks", "fix_causes"} {
		t.Run("MG-8_an_unwritable_"+table+"_row_queues_no_fix_task", func(t *testing.T) {
			r, h := setup(t)
			r.fault(table, "INSERT")
			if out, _, err := call(r, h); out != renewNone || err == nil {
				t.Errorf("renewCIFix = %v, %v, want an error", out, err)
			}
			r.clearFault(table, "INSERT")
			r.fixIs("f1")
		})
	}
	t.Run("MG-8_a_missing_fix_task_is_an_error_and_not_a_lost_one", func(t *testing.T) {
		r, _ := setup(t)
		lost, readErr, err := r.s.fixLost(t.Context(), alphaProject(t, r.cfg), missingTask)
		if lost || readErr != nil || !errors.Is(err, store.ErrNotFound) {
			t.Errorf("fixLost = %v, %v, %v, want ErrNotFound", lost, readErr, err)
		}
	})
	t.Run("MG-8_a_nothing_whose_run_moved_on_or_is_missing_ends_no_task", func(t *testing.T) {
		r, _ := setup(t)
		p := alphaProject(t, r.cfg)
		if err := r.s.adoptedNothingEnd(t.Context(), p, r.run(RunID("f1", 1)), textNoDefect); err != nil {
			t.Errorf("adoptedNothingEnd of a working run = %v, want nil", err)
		}
		if got := r.task("f1").State; got != model.TaskRunning {
			t.Errorf("f1 = %s, want it still running", got)
		}
		if err := r.s.adoptedNothingEnd(t.Context(), p, model.Run{ID: "x-1"}, textNoDefect); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("adoptedNothingEnd of a missing run = %v, want ErrNotFound", err)
		}
	})
	t.Run("MG-8_a_run_of_the_red_head_still_going_waits_for_its_log", func(t *testing.T) {
		r, h := setup(t)
		r.s.d.FailLog = &pendingThenLog{pending: 1}
		if out, readErr, err := call(r, h); out != renewWait || readErr != nil || err != nil {
			t.Errorf("renewCIFix = %v, %v, %v, want a wait", out, readErr, err)
		}
		r.fixIs("f1")
	})
}
