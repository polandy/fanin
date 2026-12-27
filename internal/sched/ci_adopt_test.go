package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// fakeCIFixes answers per PR number: fixes says a PR fixes the red base, merged that it is merged, broken that it is
// red or closed.
type fakeCIFixes struct {
	mu     sync.Mutex
	fixes  map[int]bool
	merged map[int]bool
	broken map[int]bool
	err    error
	// jobsErr fails RedJobs, which still names the jobs; asked are the jobs of the last FixesRed.
	jobsErr error
	asked   []RedJob
	// started gets a value as a Merged read begins and release, when set, holds that read until it is closed.
	started, release chan struct{}
}

func (f *fakeCIFixes) RedJobs(_ context.Context, _ config.Project, red []forge.Check) ([]RedJob, error) {
	offLoop("CIFixes.RedJobs")
	f.mu.Lock()
	defer f.mu.Unlock()
	var jobs []RedJob
	for _, c := range red {
		jobs = append(jobs, RedJob{Check: c.Name})
	}
	return jobs, f.jobsErr
}

func (f *fakeCIFixes) FixesRed(_ context.Context, _ config.Project, pr int, red []RedJob) (bool, error) {
	offLoop("CIFixes.FixesRed")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = red
	return f.fixes[pr], f.err
}

func (f *fakeCIFixes) Broken(_ context.Context, _ config.Project, pr int) (bool, error) {
	offLoop("CIFixes.Broken")
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.broken[pr], f.err
}

// turnRed makes PR pr read as broken from now on.
func (f *fakeCIFixes) turnRed(pr int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broken = map[int]bool{pr: true}
}

func (f *fakeCIFixes) Merged(_ context.Context, _ config.Project, pr int) (bool, error) {
	offLoop("CIFixes.Merged")
	if f.started != nil {
		f.started <- struct{}{}
	}
	if f.release != nil {
		<-f.release
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.merged[pr], f.err
}

const redSHA2 = "ccc333"

// taskIDs lists the open tasks of alpha.
func (r *mergeRig) taskIDs() []model.TaskID {
	r.t.Helper()
	tasks, err := r.st.OpenTasks(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	var ids []model.TaskID
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	slices.Sort(ids)
	return ids
}

// ciHoldsSet counts the hold_set events of ci holds.
func (r *mergeRig) ciHoldsSet() int {
	r.t.Helper()
	evs, err := r.st.EventsAfter(r.t.Context(), 0, 10_000)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventHoldSet && strings.HasPrefix(ev.Detail, string(model.HoldCI)+" hold ") {
			n++
		}
	}
	return n
}

func TestCIHoldAdoptsAFix(t *testing.T) {
	parallel(t)
	t.Run("MG-8_a_green_PR_touching_the_failing_job_becomes_the_fix_and_the_hold_is_not_duplicated", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.ciFixes = &fakeCIFixes{fixes: map[int]bool{prNumber: true}}
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a2")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || hs[0].FixTask != "a1" || hs[0].BaseSHA != redSHA {
			t.Fatalf("holds = %+v, want one ci hold on a1 for %s", hs, redSHA)
		}
		if got := r.taskIDs(); !slices.Equal(got, []model.TaskID{"a1", "a2"}) {
			t.Errorf("tasks = %v, want no new fix task", got)
		}
		want := fmt.Sprintf(SuspectFixExistsDetail, "a1", checkBuild)
		if evs := r.events("a1", model.EventSuspectTest); len(evs) != 1 || evs[0] != want {
			t.Errorf("suspect_test events on a1 = %+v, want one with detail %q", evs, want)
		}
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		r.until(r.taskIn("a2", model.TaskDone))
		if got := r.holds(); len(got) != 0 {
			t.Errorf("holds = %+v, want the hold lifted by the fix's merge", got)
		}
		if n := r.ciHoldsSet(); n != 1 {
			t.Errorf("hold_set events = %d, want 1: the red head must not re-open a hold", n)
		}
	})

	t.Run("MG-8_an_adoption_event_that_cannot_be_written_leaves_the_hold_standing", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase(), unsettledBase()}}
		r.baseCI = base
		r.ciFixes = &fakeCIFixes{fixes: map[int]bool{prNumber: true}}
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.sql(`CREATE TRIGGER fault_adoption BEFORE INSERT ON events WHEN NEW.type_id = (SELECT id FROM event_types
			WHERE name = 'suspect_test') BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		r.goMerge("a2")
		r.until(func() bool { return r.hasEvent("a2", model.EventMergeHeld)() || r.logged(stepFailed)() })
		r.advance(RetryAfter + ReconcileEvery)
		r.noBackground()
		if merges := r.log.all(); len(merges) != 0 || len(r.holds()) != 1 {
			t.Fatalf("merges = %v, holds = %+v, want none past the one ci hold", merges, r.holds())
		}
		if !r.logged(CIAdoptionUnrecordedLog)() {
			t.Errorf("log lacks %q", CIAdoptionUnrecordedLog)
		}
		r.fixIs("a1")
		r.noMerge()
		if got, err := r.s.adoptedFix(t.Context(), r.holds()[0]); got || err != nil {
			t.Errorf("adoptedFix = %v, %v, want false without the event, so the owner is asked", got, err)
		}
	})

	t.Run("MG-8_a_PR_that_does_not_fix_the_job_gets_a_new_fix_task", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.ciFixes = &fakeCIFixes{}
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a2")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || hs[0].FixTask == "a1" || hs[0].FixTask == "a2" {
			t.Errorf("holds = %+v, want a hold on a new fix task", hs)
		}
		if evs := r.events("a1", model.EventSuspectTest); len(evs) != 0 {
			t.Errorf("suspect_test events on a1 = %+v, want none", evs)
		}
	})

	t.Run("MG-8_a_task_of_another_project_is_no_fix_candidate", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		for _, project := range []string{projAlpha, projBash} {
			task := ownerTask(model.TaskID("t-" + project))
			task.Project = project
			r.addTask(task)
		}
		r.start()
		got, err := r.s.openFixCandidates(t.Context(), projAlpha)
		if err != nil || len(got) != 1 || got[0].Project != projAlpha {
			t.Errorf("openFixCandidates = %+v, %v, want only the task of %s", got, err, projAlpha)
		}
	})

	t.Run("MG-8_an_unreadable_workflow_path_queues_an_own_fix_task", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		fixes := &fakeCIFixes{jobsErr: errBaseCI}
		r.ciFixes = fixes
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a2")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 || !strings.HasPrefix(r.task(hs[0].FixTask).Title, CIFixTitle) {
			t.Fatalf("holds = %+v, want one hold on its own fix task", hs)
		}
		if !r.logged(CIWorkflowUnreadLog)() {
			t.Errorf("log lacks %q", CIWorkflowUnreadLog)
		}
		if want := []RedJob{{Check: checkBuild}}; !slices.Equal(fixes.asked, want) {
			t.Errorf("FixesRed got jobs %+v, want %+v", fixes.asked, want)
		}
	})

	t.Run("MG-8_an_unfinished_fix_task_of_an_earlier_hold_is_adopted", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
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
			fix.Project, fix.Shape, fix.After, fix.Title = projAlpha, model.ShapePR, []model.TaskID{"a0"},
				CIFixTitle+baseMain
			return tx.CreateTask(ctx, fix)
		})
		r.ready("a1", prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		if hs := r.holds(); len(hs) != 1 || hs[0].FixTask != "f1" {
			t.Errorf("holds = %+v, want one ci hold on f1", hs)
		}
	})

	t.Run("MG-8_an_unreadable_PR_goes_to_the_owner_and_opens_no_hold", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.ciFixes = &fakeCIFixes{err: errBaseCI}
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a2")
		r.until(r.taskIn("a2", model.TaskNeedsOwner))
		if got := r.lastDetail("a2"); !strings.Contains(got, errBaseCI.Error()) {
			t.Errorf("task detail = %q, want the cause", got)
		}
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none: an unreadable PR is no verdict", hs)
		}
	})
}

func TestCIHoldLiftedStaysLifted(t *testing.T) {
	parallel(t)
	t.Run("MG-8_a_lifted_hold_does_not_re-open_for_the_same_red_head_but_for_a_new_one", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.baseCI = base
		r.start()
		r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		h := r.holds()[0]
		r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, h.ID) })
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.holds(); len(got) != 0 {
			t.Fatalf("holds = %+v, want none for the same red head", got)
		}
		if n := r.ciHoldsSet(); n != 1 {
			t.Errorf("hold_set events = %d, want 1", n)
		}
		red2 := redBase()
		red2.SHA = redSHA2
		base.set(red2)
		r.goMerge("a2")
		r.until(r.hasEvent("a2", model.EventMergeHeld))
		if hs := r.holds(); len(hs) != 1 || hs[0].BaseSHA != redSHA2 {
			t.Errorf("holds = %+v, want a new hold for %s", hs, redSHA2)
		}
	})
}

func TestCIHoldLiftedByHandStaysLifted(t *testing.T) {
	parallel(t)
	t.Run("MG-17_after_a_hold_lift_no_hold_and_no_fix_task_for_the_same_red_head_while_the_next_merge_goes_through",
		func(t *testing.T) {
			r := newMergeRig(t, mergeConfig())
			base := &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
			r.baseCI = base
			r.start()
			r.readyAll([]model.TaskID{"a1", "a2"}, prNumber, prSecond)
			r.goMerge("a1")
			r.until(r.hasEvent("a1", model.EventMergeHeld))
			h := r.holds()[0]
			r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.LiftHold(ctx, h.ID) })
			r.until(r.taskIn("a1", model.TaskDone))
			fixes := slices.DeleteFunc(r.taskIDs(), func(id model.TaskID) bool { return id == "a2" })
			r.goMerge("a2")
			r.until(r.taskIn("a2", model.TaskDone))
			if got := r.holds(); len(got) != 0 {
				t.Errorf("holds = %+v, want none for the same red head", got)
			}
			if n := r.ciHoldsSet(); n != 1 {
				t.Errorf("hold_set events = %d, want 1", n)
			}
			if got := r.taskIDs(); !slices.Equal(got, fixes) {
				t.Errorf("open tasks = %v, want %v: no new fix task", got, fixes)
			}
		})
}

func TestCIHoldFixMergedElsewhere(t *testing.T) {
	parallel(t)
	setup := func(t *testing.T, fixes *fakeCIFixes) (*mergeRig, model.Hold) {
		t.Helper()
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.ciFixes = fixes
		r.start()
		return r, r.queuedFixHoldPR(prNumber)
	}
	t.Run("MG-8_a_fix_PR_merged_by_someone_else_lifts_the_hold_and_ends_the_duplicates", func(t *testing.T) {
		r, h := setup(t, &fakeCIFixes{merged: map[int]bool{prNumber: true}})
		r.advance(CIHoldRecheck)
		// the red base may open a new hold at once; only the original one must be gone
		r.until(func() bool { return !slices.ContainsFunc(r.holds(), func(a model.Hold) bool { return a.ID == h.ID }) })
		r.until(r.taskIn("f1", model.TaskCanceled))
		r.until(r.taskIn("d1", model.TaskCanceled))
		want := string(model.HoldCI) + " hold " + h.ID + " lifted: " + CIFixMergedNote + "42"
		if got := r.events("f1", model.EventHoldLifted); len(got) != 1 || got[0] != want {
			t.Errorf("hold_lifted = %q, want %q", got, want)
		}
	})
	t.Run("MG-8_an_unreadable_fix_PR_keeps_the_hold", func(t *testing.T) {
		r, _ := setup(t, &fakeCIFixes{err: errBaseCI})
		r.advance(CIHoldRecheck)
		r.until(r.loggedN(CIUnreadLog, 1))
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
		if got := r.task("d1").State; got != model.TaskQueued {
			t.Errorf("d1 = %s, want queued", got)
		}
	})
	t.Run("MG-8_a_fix_PR_not_merged_keeps_the_hold", func(t *testing.T) {
		r, _ := setup(t, &fakeCIFixes{})
		r.advance(CIHoldRecheck)
		r.until(r.loggedN(CIHoldStaysLog, 1))
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
	})
}
