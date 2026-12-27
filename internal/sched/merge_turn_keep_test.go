package sched

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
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

// ownMergeEvents are the base merges fanind recorded for a1, each as "<head before> <commit>".
func (r *mergeRig) ownMergeEvents() []string {
	var got []string
	for _, ev := range r.fullEvents("a1", model.EventBaseMerged) {
		got = append(got, ev.Attrs[model.AttrFrom]+" "+ev.Attrs[model.AttrHead])
	}
	return got
}

func (r *mergeRig) wantOwnMerges(want ...string) {
	r.t.Helper()
	if diff := cmp.Diff(want, r.ownMergeEvents()); diff != "" {
		r.t.Errorf("recorded own merges (-want +got):\n%s", diff)
	}
}

// see SCENARIOS MG-56
func TestOwnMergeJudgement(t *testing.T) {
	parallel(t)
	t.Run("MG-56_two_own_merges_in_a_row_are_walked_back_to_the_gated_head", func(t *testing.T) {
		s := &Scheduler{d: Deps{Branches: &pureBranches{parents: map[string]string{headFourth: headThird,
			headThird: headSecond}}}}
		own := ownMerges{commits: []string{headThird, headFourth}}
		if err := s.ownHead(t.Context(), config.Project{}, model.Run{}, prNumber, headSecond, headFourth, own); err != nil {
			t.Errorf("ownHead = %v, want nil", err)
		}
		own.commits = own.commits[1:]
		if err := s.ownHead(t.Context(), config.Project{}, model.Run{}, prNumber, headSecond, headFourth, own); err == nil {
			t.Error("ownHead over a merge fanind did not make = nil, want an error")
		}
	})
	t.Run("MG-56_a_branch_work_that_cannot_judge_a_merge_leaves_the_gate", func(t *testing.T) {
		s := &Scheduler{d: Deps{Branches: &fakeBranchWork{}}}
		own := ownMerges{commits: []string{headThird}}
		if err := s.ownHead(t.Context(), config.Project{}, model.Run{}, prNumber, headSecond, headThird, own); err == nil {
			t.Error("ownHead = nil, want an error")
		}
	})
	t.Run("MG-56_an_unreadable_task_is_no_green_scope", func(t *testing.T) {
		s := &Scheduler{d: Deps{Store: closedStore(t, clock.NewManual(epoch)), Scopes: newFakeScopes()}}
		if err := s.ownScope(t.Context(), config.Project{}, model.Run{TaskID: "a1"}, prNumber, headThird); err == nil {
			t.Error("ownScope = nil, want the store error")
		}
	})
	t.Run("MG-56_unreadable_own_merges_are_an_error_and_an_unstored_one_is_logged", func(t *testing.T) {
		var logs strings.Builder
		s := &Scheduler{d: Deps{Store: closedStore(t, clock.NewManual(epoch)),
			Log: slog.New(slog.NewTextHandler(&logs, nil))}}
		if _, err := s.ownMergesOf(t.Context(), "a1"); err == nil {
			t.Error("ownMergesOf = nil, want the store error")
		}
		s.noteOwnMerge(t.Context(), config.Project{Name: projAlpha}, model.Run{TaskID: "a1"}, headSecond, headThird)
		if !strings.Contains(logs.String(), "own base merge not recorded") {
			t.Errorf("log = %q, want the unrecorded merge", logs.String())
		}
	})
	t.Run("MG-56_a_head_seen_twice_during_its_judgement_is_gated_once", func(t *testing.T) {
		r, _, _, turn := caughtUpRig(t, headThird)
		r.f.answer(headed(pendingPR(), headThird))
		r.onLoop(func(ctx context.Context) {
			for range 2 {
				if err := r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(pendingPR(), headThird)); err != nil {
					t.Errorf("headSeen = %v, want nil", err)
				}
			}
		})
		r.noBackground()
		if got := r.startsAt(headThird); got != 1 {
			t.Errorf("gate starts on head3 = %d, want 1", got)
		}
		if diff := cmp.Diff(turn, r.turnOf("a1")); diff != "" {
			t.Errorf("place in the merge line (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-56
func TestOwnMergeRecorded(t *testing.T) {
	parallel(t)
	t.Run("MG-56_the_catch-up_before_a_review_is_recorded", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headPushed))
		r.hygiene = &scriptHygiene{reps: []hygiene.Report{{}, {Merged: true, Commit: headPushed}, {}}, onCall: func(n int) {
			if n == 2 {
				r.f.answer(noReviewPR(headPushed))
			}
		}}
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		r.wantOwnMerges(headFirst + " " + headPushed)
	})
	t.Run("MG-56_a_catch-up_that_pushed_and_then_failed_keeps_the_task_gating_on_the_new_head", func(t *testing.T) {
		pure := &pureBranches{parents: map[string]string{headThird: headSecond}}
		pure.remote = headSecond
		hy := &fakeHygiene{}
		r, sc, run := carriedGate(t, nil, func(r *mergeRig) {
			pure.rt = r.rt
			r.branches, r.hygiene = pure, hy
			r.cfg.Projects[0].Gate.NetworkOutage = config.Duration(time.Hour)
		})
		hy.setReport(hygiene.Report{Merged: true, Commit: headThird})
		hy.setErr(fmt.Errorf("%w: read the PR's files", forge.ErrNetwork))
		r.onLoop(func(ctx context.Context) {
			if err := r.s.catchUpThenReview(ctx, r.alpha(), run, r.task("a1"), prNumber, headSecond); err != nil {
				t.Errorf("catchUpThenReview = %v, want nil", err)
			}
		})
		r.noBackground()
		r.wantOwnMerges(headSecond + " " + headThird)
		r.sees(headThird)
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("task = %s, want %s: %q", got, model.TaskGating, r.lastDetail("a1"))
		}
		if starts, left := r.startsAt(headThird), r.left(); starts != 1 || left != 0 {
			t.Errorf("gate starts on head3 = %d, moves back to running = %d; want 1 and none", starts, left)
		}
		if !sc.scopedOn(headThird) {
			t.Error("fanin/scope never posted on head3")
		}
	})
	t.Run("MG-56_the_catch-up_before_the_go_question_is_recorded", func(t *testing.T) {
		g := newGoRig(t)
		g.base.moves(goH0)
		g.asked()
		g.wantOwnMerges(goH0 + " " + goM1)
	})
}
