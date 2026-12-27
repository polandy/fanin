package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

// headFourth is the head a foreign push gives after fanind's own merge head3.
const headFourth = "head4"

// lateMerge is a forge that merges the base into head2 at once, as commit, while the PR goes on answering head2.
type lateMerge struct {
	mu      sync.Mutex
	commit  string
	updates []string
}

func (b *lateMerge) Behind(_ context.Context, _ config.Project, _ int, head string) (int, error) {
	offLoop("BaseSync.Behind")
	if head == headSecond {
		return 1, nil
	}
	return 0, nil
}

func (b *lateMerge) UpdateBranch(_ context.Context, _ config.Project, _ int, head string) (string, error) {
	offLoop("BaseSync.UpdateBranch")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, head)
	return b.commit, nil
}

// caughtUpRig is a task with the merge turn on a carried gate, whose run reported late: fanind has merged the base into
// head2 as commit and the catch-up has ended, but no head read has seen the new head. It returns the task's place too.
func caughtUpRig(t *testing.T, commit string) (*mergeRig, *fakeScopes, *pureBranches, model.MergeTurn) {
	t.Helper()
	pure := &pureBranches{parents: map[string]string{headThird: headSecond}, errs: map[string]error{}}
	pure.remote = headSecond
	sync := &lateMerge{commit: commit}
	r, sc, run := carriedGate(t, nil, func(r *mergeRig) {
		pure.rt = r.rt
		r.branches, r.baseSync = pure, sync
	})
	r.report(run, donePR)
	r.until(r.runIn(run.ID, model.RunReported))
	r.noBackground()
	r.f.answer(headed(greenPR(), headSecond))
	r.gateReads("a1")
	if diff := cmp.Diff([]string{headSecond}, sync.updates); diff != "" {
		t.Fatalf("branch updates (-want +got):\n%s", diff)
	}
	turn := r.turnOf("a1")
	if !turn.HasTurn() {
		t.Fatalf("a1 has no merge turn after its catch-up: %+v", turn)
	}
	r.onLoop(func(context.Context) {
		if r.s.catchingUpOn("a1") || r.s.inFlight("a1", model.LeaseMerge) {
			t.Error("the catch-up is still in flight, want it ended")
		}
	})
	return r, sc, pure, turn
}

// turnOf is the place of id in the merge line, the zero value when it has none.
func (r *mergeRig) turnOf(id model.TaskID) model.MergeTurn {
	r.t.Helper()
	turns, err := r.st.MergeTurns(r.t.Context())
	if err != nil {
		r.t.Fatal(err)
	}
	if i := slices.IndexFunc(turns, func(m model.MergeTurn) bool { return m.TaskID == id }); i >= 0 {
		return turns[i]
	}
	return model.MergeTurn{}
}

// sees brings sha to the loop as the present PR head, with its CI pending.
func (r *mergeRig) sees(sha string) {
	r.t.Helper()
	r.noBackground()
	r.f.answer(headed(pendingPR(), sha))
	r.headSeen(projAlpha, headBranch)
	r.noBackground()
}

// left counts how often a1 went back to running for a moved head.
func (r *mergeRig) left() int {
	n := 0
	for _, d := range r.events("a1", model.EventTaskState) {
		if d == HeadDetail {
			n++
		}
	}
	return n
}

// see SCENARIOS MG-56
func TestOwnMergeKeepsThePlaceInLine(t *testing.T) {
	parallel(t)
	kept := func(t *testing.T, r *mergeRig, sc *fakeScopes, want model.MergeTurn) {
		t.Helper()
		if got := r.startsAt(headThird); got != 1 {
			t.Errorf("gate starts on head3 = %d, want 1", got)
		}
		if diff := cmp.Diff(want, r.turnOf("a1")); diff != "" {
			t.Errorf("place in the merge line (-want +got):\n%s", diff)
		}
		if got := r.left(); got != 0 {
			t.Errorf("moves back to running = %d, want none", got)
		}
		if !sc.scopedOn(headThird) {
			t.Error("fanin/scope never posted on head3")
		}
	}
	for name, commit := range map[string]string{"": headThird, "_the_forge_named_no_commit_for": ""} {
		t.Run("MG-56_a_late_head_read_of_an_own_merge"+name+"_keeps_the_turn_and_merges", func(t *testing.T) {
			r, sc, _, turn := caughtUpRig(t, commit)
			r.sees(headThird)
			kept(t, r, sc, turn)
			r.f.answer(headed(greenPR(), headThird))
			r.gateReads("a1")
			r.until(r.taskIn("a1", model.TaskDone))
			if diff := cmp.Diff([]string{headThird}, r.m.boundHeads()); diff != "" {
				t.Errorf("merged heads (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("MG-56_a_restart_between_the_catch-up_and_the_head_read_keeps_the_turn", func(t *testing.T) {
		r, sc, _, turn := caughtUpRig(t, headThird)
		r.restart()
		r.sees(headThird)
		kept(t, r, sc, turn)
	})

	t.Run("MG-56_a_foreign_push_after_the_gated_own_merge_still_leaves", func(t *testing.T) {
		r, sc, pure, _ := caughtUpRig(t, headThird)
		r.sees(headThird)
		pure.setErr(headFourth, fmt.Errorf("%w: a worker commit", ErrNotPure))
		r.sees(headFourth)
		r.wantLeft(sc, headFourth)
	})
}

// setErr makes every later judgement of commit fail with err.
func (b *pureBranches) setErr(commit string, err error) {
	b.guard.Lock()
	defer b.guard.Unlock()
	b.errs[commit] = err
}

// setParent makes commit a pure base merge onto parent.
func (b *pureBranches) setParent(commit, parent string) {
	b.guard.Lock()
	defer b.guard.Unlock()
	b.parents[commit] = parent
}

// wantLeft checks that a1 left its gate for sha, lost its place and had the scope of sha checked.
func (r *mergeRig) wantLeft(sc *fakeScopes, sha string) {
	r.t.Helper()
	if got := r.left(); got != 1 {
		r.t.Errorf("moves back to running = %d, want 1", got)
	}
	if got := r.turnOf("a1"); got.TaskID != "" {
		r.t.Errorf("place in the merge line = %+v, want none", got)
	}
	if !sc.scopedOn(sha) {
		r.t.Errorf("fanin/scope never posted on %s", sha)
	}
}

// see SCENARIOS MG-56, GH-105
func TestForeignHeadLosesThePlaceInLine(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name, commit, head string
		// set prepares the judgement of head.
		set func(*pureBranches, *fakeScopes)
	}{
		{"a_push_instead_of_the_own_merge", headThird, headFourth, func(b *pureBranches, _ *fakeScopes) {
			b.setErr(headFourth, fmt.Errorf("%w: a worker commit", ErrNotPure))
		}},
		{"a_pure_merge_somebody_else_made_on_top_of_the_own_merge", headThird, headFourth, func(b *pureBranches, _ *fakeScopes) {
			b.setParent(headFourth, headThird)
		}},
		{"a_pure_merge_somebody_else_made", headFourth, headThird, func(*pureBranches, *fakeScopes) {}},
		{"an_own_merge_onto_a_push_nobody_gated", headThird, headThird, func(b *pureBranches, _ *fakeScopes) {
			b.setParent(headThird, headFourth)
			b.setErr(headFourth, fmt.Errorf("%w: a worker commit", ErrNotPure))
		}},
		{"an_own_merge_that_cannot_be_read", headThird, headThird, func(b *pureBranches, _ *fakeScopes) {
			b.setErr(headThird, errors.New("fetch failed"))
		}},
		{"an_own_merge_whose_scope_cannot_be_posted", headThird, headThird, func(_ *pureBranches, sc *fakeScopes) {
			sc.mu.Lock()
			defer sc.mu.Unlock()
			sc.err = errors.New("status refused")
		}},
		{"an_own_merge_whose_scope_is_red", headThird, headThird, func(_ *pureBranches, sc *fakeScopes) {
			sc.mu.Lock()
			defer sc.mu.Unlock()
			sc.stateFor = func([]string) forge.StatusState { return forge.StatusFailure }
		}},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("MG-56_%s_leaves_the_gate_restart_%t", tc.name, restart), func(t *testing.T) {
				r, sc, pure, _ := caughtUpRig(t, tc.commit)
				tc.set(pure, sc)
				if restart {
					r.restart()
				}
				r.sees(tc.head)
				r.wantLeft(sc, tc.head)
			})
		}
	}
}
