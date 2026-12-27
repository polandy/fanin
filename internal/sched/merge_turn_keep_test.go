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
	"github.com/polandy/fanin/internal/drain"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/scope"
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
func caughtUpRig(t *testing.T, commit string, opts ...func(*mergeRig)) (*mergeRig, *fakeScopes, *pureBranches, model.MergeTurn) {
	t.Helper()
	pure := &pureBranches{parents: map[string]string{headThird: headSecond}, errs: map[string]error{}}
	pure.remote = headSecond
	sync := &lateMerge{commit: commit}
	r, sc, run := carriedGate(t, nil, append(opts, func(r *mergeRig) {
		pure.rt = r.rt
		r.branches, r.baseSync = pure, sync
	})...)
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
	t.Run("MG-56_a_late_head_read_of_an_own_merge_keeps_the_turn_and_merges", func(t *testing.T) {
		r, sc, _, turn := caughtUpRig(t, headThird)
		r.sees(headThird)
		kept(t, r, sc, turn)
		r.f.answer(headed(greenPR(), headThird))
		r.gateReads("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headThird}, r.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
	})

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
		{"a_pure_merge_when_the_forge_named_no_commit", "", headFourth, func(b *pureBranches, _ *fakeScopes) {
			b.setParent(headFourth, headSecond)
		}},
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

// see SCENARIOS MG-56, PH-19
func TestOwnMergeHygiene(t *testing.T) {
	parallel(t)
	const dup = "two files carry the number 0007; renumber yours"
	for _, tc := range []struct {
		name string
		rep  hygiene.Report
		err  error
		// nudges is how often the worker is sent back for the broken rule.
		nudges int
	}{
		{"a_duplicate_number", hygiene.Report{Violations: []string{dup}}, nil, 1},
		{"a_worktree_in_use", hygiene.Report{InUse: &hygiene.InUse{Dir: "/srv/a1"}}, nil, 0},
		{"a_hygiene_that_cannot_be_read", hygiene.Report{}, errors.New("fetch failed"), 0},
	} {
		t.Run("MG-56_an_own_merge_with_"+tc.name+"_leaves_the_gate", func(t *testing.T) {
			hy := &fakeHygiene{}
			r, _, _, _ := caughtUpRig(t, headThird, func(r *mergeRig) { r.hygiene = hy })
			hy.setReport(tc.rep)
			hy.setErr(tc.err)
			r.sees(headThird)
			if starts, left := r.startsAt(headThird), r.left(); starts != 0 || left != 1 {
				t.Errorf("gate starts on head3 = %d, moves back to running = %d; want none and 1", starts, left)
			}
			if got := r.turnOf("a1"); got.TaskID != "" {
				t.Errorf("place in the merge line = %+v, want none", got)
			}
			nudges := slices.DeleteFunc(r.events("a1", model.EventWorkerNudged), func(d string) bool {
				return d != string(prompt.NudgeHygiene)
			})
			if len(nudges) != tc.nudges {
				t.Errorf("hygiene nudges = %d, want %d", len(nudges), tc.nudges)
			}
		})
	}

	for _, err := range []error{nil, errors.New("read the PR's files")} {
		t.Run(fmt.Sprintf("MG-56_a_base_merge_made_by_the_hygiene_of_an_own_merge_is_gated_instead_err_%t", err != nil),
			func(t *testing.T) {
				hy := &mergingHygiene{on: headThird, commit: headFourth, err: err}
				r, sc, pure, turn := caughtUpRig(t, headThird, func(r *mergeRig) { r.hygiene = hy })
				pure.setParent(headFourth, headThird)
				hy.pushed = func() { r.f.answer(headed(pendingPR(), headFourth)) }
				r.sees(headThird)
				if third, fourth := r.startsAt(headThird), r.startsAt(headFourth); third != 0 || fourth != 1 {
					t.Errorf("gate starts on head3 = %d, on head4 = %d; want none and 1", third, fourth)
				}
				if diff := cmp.Diff(turn, r.turnOf("a1")); diff != "" {
					t.Errorf("place in the merge line (-want +got):\n%s", diff)
				}
				if !sc.scopedOn(headFourth) {
					t.Error("fanin/scope never posted on head4")
				}
				r.wantOwnMerges(headSecond+" "+headThird, headThird+" "+headFourth)
			})
	}

	t.Run("MG-56_a_drain_leaves_an_own_merge_to_a_later_read", func(t *testing.T) {
		hy := &fakeHygiene{}
		r, _, _, turn := caughtUpRig(t, headThird, func(r *mergeRig) { r.hygiene, r.drainSw = hy, drain.New() })
		before := len(hy.tidied())
		r.drainSw.Start()
		r.onLoop(func(ctx context.Context) {
			if err := r.s.headSeen(ctx, r.alpha(), "a1", prNumber, headed(pendingPR(), headThird)); err != nil {
				t.Errorf("headSeen = %v, want nil", err)
			}
		})
		r.noBackground()
		if got := len(hy.tidied()); got != before {
			t.Errorf("hygiene runs in drain = %d, want none", got-before)
		}
		if diff := cmp.Diff(turn, r.turnOf("a1")); diff != "" {
			t.Errorf("place in the merge line (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-56, MG-43
func TestGoOverTheHygieneOfAnOwnMerge(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"that_ended_well_carries_the_go", nil},
		{"that_failed_ends_the_go", errors.New("read the PR's files")},
		{"that_lost_the_network_ends_the_go", fmt.Errorf("%w: read the PR's files", forge.ErrNetwork)},
	} {
		t.Run("MG-56_a_base_merge_by_a_hygiene_"+tc.name, func(t *testing.T) {
			hy := &mergingHygiene{on: headThird, commit: headFourth, err: tc.err}
			g := &goRig{bw: &pureBranches{parents: map[string]string{headThird: headSecond, headFourth: headThird}}}
			g.bw.remote = headSecond
			r, _, run := carriedGate(t, nil, func(r *mergeRig) {
				g.bw.rt = r.rt
				g.base = &movingBase{f: r.f, behind: map[string]bool{}, ids: map[string]string{headSecond: headThird}}
				r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
				r.branches, r.baseSync, r.hygiene = g.bw, g.base, hy
			})
			g.mergeRig = r
			hy.pushed = func() { r.f.answer(headed(pendingPR(), headFourth)) }
			r.report(run, donePR)
			r.until(r.runIn(run.ID, model.RunReported))
			r.noBackground()
			r.f.mu.Lock()
			r.f.files = []string{guardedMakefile}
			r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
			r.f.mu.Unlock()
			r.f.answer(headed(greenPR(), headSecond))
			r.gateReads("a1")
			g.untilAsked(1)
			g.base.moves(headSecond)
			g.answerGo()
			g.step(func() bool { return len(g.base.updated()) == 1 })
			turn := r.turnOf("a1")
			if !turn.HasTurn() {
				t.Fatalf("a1 has no merge turn after its catch-up: %+v", turn)
			}
			r.sees(headThird)
			if diff := cmp.Diff(turn, r.turnOf("a1")); diff != "" {
				t.Errorf("place in the merge line (-want +got):\n%s", diff)
			}
			r.wantOwnMerges(headSecond+" "+headThird, headThird+" "+headFourth)
			r.f.answer(headed(greenPR(), headFourth))
			r.gateReads("a1")
			if tc.err != nil {
				g.asksAgainFor(headFourth, "fanind did not make commit "+headFourth)
				return
			}
			g.step(func() bool { return r.task("a1").State == model.TaskDone })
			if diff := cmp.Diff([]string{headFourth}, r.m.boundHeads()); diff != "" {
				t.Errorf("merged heads (-want +got):\n%s", diff)
			}
		})
	}
}

// mergingHygiene pushes the base merge commit once when it tidies the head on, and answers err along with it.
type mergingHygiene struct {
	mu         sync.Mutex
	on, commit string
	err        error
	pushed     func()
	done       bool
}

func (h *mergingHygiene) Tidy(_ context.Context, _ config.Project, _ model.Task, head forge.PR) (hygiene.Report, error) {
	offLoop("Hygiene.Tidy")
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.done || head.HeadSHA != h.on {
		return hygiene.Report{}, nil
	}
	h.done = true
	h.pushed()
	return hygiene.Report{Merged: true, Commit: h.commit}, h.err
}

// see SCENARIOS MG-56, SC-24
func TestOwnMergeRecordsImpliedFiles(t *testing.T) {
	parallel(t)
	t.Run("MG-56_implied_files_of_an_own_merge_are_recorded_as_one_decision", func(t *testing.T) {
		r, sc, _, _ := caughtUpRig(t, headThird)
		sc.mu.Lock()
		sc.implied = []scope.Implied{{Path: "internal/scope/a_test.go", Rule: scope.RuleTestSibling}}
		sc.mu.Unlock()
		r.sees(headThird)
		ds, err := r.st.Decisions(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		if len(ds) != 1 || ds[0].DecidedBy != model.ActorFanind || !strings.Contains(ds[0].Question, "a_test.go") {
			t.Errorf("decisions = %+v, want one by fanind naming a_test.go", ds)
		}
		if got := r.startsAt(headThird); got != 1 {
			t.Errorf("gate starts on head3 = %d, want 1", got)
		}
	})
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
		own := []string{headThird, headFourth}
		if err := s.ownHead(t.Context(), config.Project{}, headSecond, headFourth, own); err != nil {
			t.Errorf("ownHead = %v, want nil", err)
		}
		own = own[1:]
		if err := s.ownHead(t.Context(), config.Project{}, headSecond, headFourth, own); err == nil {
			t.Error("ownHead over a merge fanind did not make = nil, want an error")
		}
		own = append(own, "older1", "older2")
		if err := s.ownHead(t.Context(), config.Project{}, headSecond, headFourth, own); err == nil {
			t.Error("ownHead over a foreign merge with more own merges than steps = nil, want an error")
		}
	})
	t.Run("MG-56_a_branch_work_that_cannot_judge_a_merge_leaves_the_gate", func(t *testing.T) {
		s := &Scheduler{d: Deps{Branches: &fakeBranchWork{}}}
		own := []string{headThird}
		if err := s.ownHead(t.Context(), config.Project{}, headSecond, headThird, own); err == nil {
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
		if _, err := s.ownHygiene(t.Context(), config.Project{}, model.Run{TaskID: "a1"}, forge.PR{}); err != nil {
			t.Errorf("ownHygiene without a Hygiene = %v, want nil", err)
		}
		s.d.Hygiene = &fakeHygiene{}
		if _, err := s.ownHygiene(t.Context(), config.Project{}, model.Run{TaskID: "a1"}, forge.PR{}); err == nil {
			t.Error("ownHygiene = nil, want the store error")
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
		hy.setReport(hygiene.Report{})
		hy.setErr(nil)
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
