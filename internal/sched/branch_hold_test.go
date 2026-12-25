package sched

import (
	"errors"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

func TestBranchesHold(t *testing.T) {
	parallel(t)
	setup := func(t *testing.T, fixes *fakeCIFixes, scope model.HoldScope) (*mergeRig, model.Hold) {
		t.Helper()
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{greenBase()}}
		r.ciFixes = fixes
		r.start()
		return r, r.queuedFixHoldScoped(prNumber, scope)
	}
	gone := func(r *mergeRig, h model.Hold) func() bool {
		return func() bool { return !slices.ContainsFunc(r.holds(), func(a model.Hold) bool { return a.ID == h.ID }) }
	}
	t.Run("FX-2_a_base_hold_is_lifted_by_a_green_base", func(t *testing.T) {
		r, h := setup(t, &fakeCIFixes{}, model.HoldScopeBase)
		r.advance(CIHoldRecheck)
		r.until(gone(r, h))
		r.until(r.taskIn("f1", model.TaskCanceled))
	})
	t.Run("FX-2_a_branches_hold_survives_a_green_base_and_is_lifted_by_its_fix_merge", func(t *testing.T) {
		fixes := &fakeCIFixes{}
		r, h := setup(t, fixes, model.HoldScopeBranches)
		r.advance(CIHoldRecheck)
		r.until(r.loggedN(CIHoldStaysLog, 1))
		if hs := r.holds(); len(hs) != 1 || hs[0].Scope != model.HoldScopeBranches {
			t.Fatalf("holds = %+v, want the branches hold kept on a green base", hs)
		}
		fixes.mu.Lock()
		fixes.merged = map[int]bool{prNumber: true}
		fixes.mu.Unlock()
		r.advance(CIHoldRecheck)
		r.until(gone(r, h))
		r.onLoopUntil(func() bool { return !r.s.ciReading[h.ID] })
		for _, id := range []model.TaskID{"f1", "d1"} {
			if got := r.task(id).State; got != model.TaskQueued {
				t.Errorf("task %s = %s, want a not-yet-started fix of a branches hold left queued", id, got)
			}
		}
	})
	t.Run("MG-8_a_tick_while_the_hold_is_being_re-read_starts_no_second_read", func(t *testing.T) {
		fixes := &fakeCIFixes{started: make(chan struct{}, 1), release: make(chan struct{})}
		r, _ := setup(t, fixes, model.HoldScopeBranches)
		r.clk.Advance(CIHoldRecheck)
		r.await(fixes.started)
		r.advance(CIHoldRecheck)
		r.until(func() bool { return r.timers("f1")[TimerCIHold].Equal(r.clk.Now().Add(CIHoldRecheck)) })
		r.quiet()
		close(fixes.release)
		r.until(r.loggedN(CIHoldStaysLog, 1))
		if len(fixes.started) != 0 {
			t.Error("the second tick started another read")
		}
	})
	t.Run("FX-2_an_unreadable_fix_PR_keeps_a_branches_hold", func(t *testing.T) {
		r, _ := setup(t, &fakeCIFixes{err: errors.New("forge down")}, model.HoldScopeBranches)
		r.advance(CIHoldRecheck)
		r.until(r.loggedN(CIUnreadLog, 1))
		if hs := r.holds(); len(hs) != 1 {
			t.Errorf("holds = %+v, want the hold kept", hs)
		}
	})
}
