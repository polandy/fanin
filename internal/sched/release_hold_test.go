package sched

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// releasePR is the PR a release hold waits for; it is no fanin task.
const releasePR = 7

var errPRView = errors.New("PR view down")

// releaseViews is a PRViews whose PR states the test sets, or that fails with err.
type releaseViews struct {
	mu     sync.Mutex
	states map[int]forge.PRState
	err    error
	// after runs once the state is read, off the loop, before the scheduler posts its answer.
	after func()
}

func (v *releaseViews) PRView(_ context.Context, _ config.Project, pr int) (forge.PR, error) {
	offLoop("PRs.PRView")
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.after != nil {
		defer v.after()
	}
	if v.err != nil {
		return forge.PR{}, v.err
	}
	return forge.PR{Number: pr, State: v.states[pr]}, nil
}

func (v *releaseViews) set(pr int, state forge.PRState) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.states[pr] = state
}

// releaseHoldRig is a merge rig whose release PR reads open, with a release hold on pr opened by hand.
func releaseHoldRig(t *testing.T, pr int) (*mergeRig, *releaseViews, string) {
	t.Helper()
	r := newMergeRig(t, mergeConfig())
	views := &releaseViews{states: map[int]forge.PRState{releasePR: forge.StateOpen}}
	r.prs = views
	r.start()
	id, err := r.owner().AddReleaseHold(t.Context(), projAlpha, pr, "release v1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	return r, views, id
}

// heldGreen readies a1 with PR 42, gives the go and waits until a hold pauses its merge.
func (r *mergeRig) heldGreen() {
	r.t.Helper()
	r.readyAll([]model.TaskID{"a1"}, prNumber)
	r.goMerge("a1")
	r.until(r.hasEvent("a1", model.EventMergeHeld))
}

// see SCENARIOS MG-31
func TestReleaseHold(t *testing.T) {
	parallel(t)
	t.Run("MG-31_a_release_hold_holds_every_other_merge_and_keeps_workers_running", func(t *testing.T) {
		r, _, id := releaseHoldRig(t, releasePR)
		r.heldGreen()
		held := r.events("a1", model.EventMergeHeld)
		if len(held) != 1 || !strings.Contains(held[0], "release hold "+id) {
			t.Errorf("merge_held = %q, want one naming release hold %s", held, id)
		}
		r.startAnalysis("a2")
		r.quiet()
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want gating while the release hold stands", got)
		}
		if n := len(r.log.all()); n != 0 {
			t.Errorf("merges = %d, want none", n)
		}
	})
	t.Run("MG-31_the_release_PR_closed_unmerged_lifts_the_hold_and_the_held_merge_runs", func(t *testing.T) {
		r, views, id := releaseHoldRig(t, releasePR)
		r.heldGreen()
		views.set(releasePR, forge.StateClosed)
		r.advance(ReleaseHoldRecheck)
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none", hs)
		}
		lifted := r.releaseEvents(model.EventHoldLifted)
		if len(lifted) != 1 || !strings.Contains(lifted[0], id) || !strings.Contains(lifted[0], ReleaseClosedNote) {
			t.Errorf("hold_lifted = %q, want one for %s naming %q", lifted, id, ReleaseClosedNote)
		}
	})
	t.Run("MG-31_the_release_PR_merged_elsewhere_lifts_the_hold", func(t *testing.T) {
		r, views, _ := releaseHoldRig(t, releasePR)
		r.heldGreen()
		views.set(releasePR, forge.StateMerged)
		r.advance(ReleaseHoldRecheck)
		r.until(r.taskIn("a1", model.TaskDone))
		lifted := r.releaseEvents(model.EventHoldLifted)
		if len(lifted) != 1 || !strings.Contains(lifted[0], ReleaseMergedNote) {
			t.Errorf("hold_lifted = %q, want one naming %q", lifted, ReleaseMergedNote)
		}
	})
	t.Run("MG-31_an_open_release_PR_keeps_the_hold_on_the_recheck", func(t *testing.T) {
		r, _, _ := releaseHoldRig(t, releasePR)
		r.heldGreen()
		r.advance(ReleaseHoldRecheck)
		r.noBackground()
		r.advance(ReleaseHoldRecheck)
		r.noBackground()
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the release hold", hs)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want gating", got)
		}
	})
	t.Run("MG-31_an_unreadable_release_PR_keeps_the_hold", func(t *testing.T) {
		r, views, _ := releaseHoldRig(t, releasePR)
		r.heldGreen()
		views.mu.Lock()
		views.err = errPRView
		views.mu.Unlock()
		r.advance(ReleaseHoldRecheck)
		r.noBackground()
		r.advance(ReleaseHoldRecheck)
		r.noBackground()
		if !r.logged(ReleaseUnreadLog)() {
			t.Errorf("log lacks %q", ReleaseUnreadLog)
		}
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the release hold: an unreadable PR is no verdict", hs)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want gating", got)
		}
	})
	t.Run("MG-31_a_failed_lift_keeps_the_hold_and_the_next_recheck_lifts_it", func(t *testing.T) {
		r, views, _ := releaseHoldRig(t, releasePR)
		r.heldGreen()
		views.set(releasePR, forge.StateClosed)
		viewed, resume := make(chan struct{}), make(chan struct{})
		views.after = func() {
			views.after = nil
			close(viewed)
			<-resume
		}
		r.advance(ReleaseHoldRecheck)
		<-viewed
		restore := r.renamed("holds")
		close(resume)
		r.noBackground()
		restore()
		r.advance(ReleaseHoldRecheck)
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.holds(); len(hs) != 0 {
			t.Errorf("holds = %+v, want none after the next recheck", hs)
		}
	})
	t.Run("MG-31_a_held_PR_merges_at_once_after_a_lift_by_hand", func(t *testing.T) {
		r, _, id := releaseHoldRig(t, releasePR)
		r.heldGreen()
		if err := r.owner().LiftHold(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
	})
	t.Run("MG-31_a_release_hold_never_blocks_the_release_PR_and_its_merge_lifts_it", func(t *testing.T) {
		r, _, _ := releaseHoldRig(t, prNumber)
		r.readyAll([]model.TaskID{"a1"}, prNumber)
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if held := r.events("a1", model.EventMergeHeld); len(held) != 0 {
			t.Errorf("merge_held = %q, want none: the hold never stops its own PR", held)
		}
		r.until(func() bool { return len(r.holds()) == 0 })
		lifted := r.releaseEvents(model.EventHoldLifted)
		if len(lifted) != 1 || !strings.Contains(lifted[0], ReleaseMergedNote) {
			t.Errorf("hold_lifted = %q, want one naming %q", lifted, ReleaseMergedNote)
		}
	})
}

// see SCENARIOS MG-31
func TestReleaseFreezeAuto(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name   string
		freeze string
		byHand bool
		want   int
	}{
		{"MG-31_release_freeze_auto_opens_a_release_hold_on_the_go_of_a_release_PR", config.ReleaseFreezeAuto, false, 1},
		{"MG-31_without_release_freeze_the_go_opens_no_hold", "", false, 0},
		{"MG-31_a_release_hold_by_hand_on_the_PR_gets_no_second", config.ReleaseFreezeAuto, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := releaseRig(t, config.MergePolicyAuto, nil)
			r.cfg.Projects[0].Merge.ReleaseFreeze = tc.freeze
			r.start()
			r.readyPR()
			if tc.byHand {
				if _, err := r.owner().AddReleaseHold(t.Context(), projAlpha, prNumber, "#42"); err != nil {
					t.Fatal(err)
				}
			}
			r.goMerge("a1")
			r.until(r.taskIn("a1", model.TaskDone))
			r.quiet()
			set := r.releaseEvents(model.EventHoldSet)
			if len(set) != tc.want {
				t.Fatalf("release hold_set = %q, want %d", set, tc.want)
			}
			if tc.want > 0 && !strings.Contains(set[0], "#42") {
				t.Errorf("hold_set = %q, want it to name #42", set[0])
			}
			if hs := r.holds(); len(hs) != 0 {
				t.Errorf("holds = %+v, want none once the release PR merged", hs)
			}
		})
	}
}

// releaseEvents are the details of every event of typ in the project about a release hold.
func (h *harness) releaseEvents(typ model.EventType) []string {
	h.t.Helper()
	evs, err := h.st.EventsAfter(h.t.Context(), 0, 1<<20)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		if ev.Type == typ && ev.Project == projAlpha && strings.HasPrefix(ev.Detail, string(model.HoldRelease)+" hold ") {
			out = append(out, ev.Detail)
		}
	}
	return out
}

// see SCENARIOS MG-31
func TestReleaseHoldFailures(t *testing.T) {
	parallel(t)
	auto := config.Project{Name: projAlpha, Merge: config.Merge{ReleaseFreeze: config.ReleaseFreezeAuto}}
	prTask := model.Task{ID: "a1", Project: projAlpha, Shape: model.ShapePR}
	t.Run("MG-31_an_unreadable_store_is_an_error_never_a_lift_or_a_freeze", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := wired(&Scheduler{d: Deps{Store: h.st, Clock: h.clk}, releaseReading: map[string]bool{}})
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		hold := model.Hold{ID: "h1", Project: projAlpha, Kind: model.HoldRelease, PR: releasePR}
		for name, err := range map[string]error{
			"armHolds":        s.armHolds(t.Context(), projAlpha),
			"armReleaseHolds": s.armReleaseHolds(t.Context(), projAlpha),
			"fireReleaseHold": s.fireReleaseHold(t.Context(), auto, store.Timer{Project: projAlpha, Kind: TimerReleaseHold}),
			"liftRelease":     s.liftRelease(t.Context(), hold, ReleaseMergedNote),
			"releaseMerged":   s.releaseMerged(t.Context(), auto, "a1"),
			"freezeOnGo":      s.freezeOnGo(t.Context(), auto, prTask),
		} {
			if err == nil {
				t.Errorf("%s on a closed store = nil, want an error", name)
			}
		}
	})
	t.Run("MG-31_a_lifted_hold_is_not_lifted_again_and_an_unknown_merged_task_is_an_error", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := &Scheduler{d: Deps{Store: h.st, Clock: h.clk}, releaseReading: map[string]bool{}}
		id, err := h.withOwner().AddReleaseHold(t.Context(), projAlpha, releasePR, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.releaseMerged(t.Context(), auto, "nope"); err == nil {
			t.Error("releaseMerged of an unknown task = nil, want an error")
		}
		if err := h.withOwner().LiftHold(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		hold := model.Hold{ID: id, Project: projAlpha, Kind: model.HoldRelease, PR: releasePR}
		if err := s.liftRelease(t.Context(), hold, ReleaseMergedNote); err != nil {
			t.Errorf("liftRelease of a lifted hold = %v, want nil", err)
		}
		if got := h.releaseEvents(model.EventHoldLifted); len(got) != 1 {
			t.Errorf("hold_lifted = %q, want the one lift by hand", got)
		}
	})
	t.Run("MG-31_a_go_on_a_task_without_a_PR_opens_no_hold", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := &Scheduler{d: Deps{Store: h.st, Clock: h.clk}}
		if err := s.freezeOnGo(t.Context(), auto, prTask); err != nil {
			t.Errorf("freezeOnGo = %v, want nil", err)
		}
		if hs, err := h.st.Holds(t.Context(), projAlpha); err != nil || len(hs) != 0 {
			t.Errorf("holds = %+v %v, want none", hs, err)
		}
	})
	t.Run("MG-31_without_a_PR_reader_the_hold_stays_unread", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := wired(&Scheduler{d: Deps{Store: h.st, Clock: h.clk}, releaseReading: map[string]bool{}})
		if _, err := h.withOwner().AddReleaseHold(t.Context(), projAlpha, releasePR, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.fireReleaseHold(t.Context(), auto, store.Timer{ID: "disarmed", Project: projAlpha,
			Kind: TimerReleaseHold}); err != nil {
			t.Errorf("fireReleaseHold = %v, want nil", err)
		}
		if hs, err := h.st.Holds(t.Context(), projAlpha); err != nil || len(hs) != 1 {
			t.Errorf("holds = %+v %v, want the release hold", hs, err)
		}
	})
	t.Run("MG-31_the_timer_disarms_once_no_release_hold_stands", func(t *testing.T) {
		r, _, id := releaseHoldRig(t, releasePR)
		r.until(func() bool { return r.armedKind(TimerReleaseHold) })
		if err := r.owner().LiftHold(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		r.advance(ReleaseHoldRecheck)
		r.until(func() bool { return !r.armedKind(TimerReleaseHold) })
	})
}

// armedKind reports whether a timer of kind is armed.
func (h *harness) armedKind(kind string) bool {
	h.t.Helper()
	armed, err := h.st.ArmedTimers(h.t.Context())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, t := range armed {
		if t.Kind == kind {
			return true
		}
	}
	return false
}
