package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// The heads of the go tests: the go is for goH0, fanind's catch-ups give goM1 and then goM2.
const (
	goH0 = "h0"
	goM1 = "m1"
	goM2 = "m2"
)

// pureBranches answers PureMerge from parents, or with the commit's error, and records the commits it judged.
type pureBranches struct {
	fakeBranchWork
	guard   sync.Mutex
	parents map[string]string
	errs    map[string]error
	asked   []string
}

func (b *pureBranches) OnlyMerges(context.Context, config.Project, string, string, string) (bool, error) {
	return true, nil
}

func (b *pureBranches) PureMerge(_ context.Context, _ config.Project, commit string) (string, error) {
	offLoop("PureMerges.PureMerge")
	b.guard.Lock()
	defer b.guard.Unlock()
	b.asked = append(b.asked, commit)
	if err := b.errs[commit]; err != nil {
		return "", err
	}
	return b.parents[commit], nil
}

func (b *pureBranches) judged() []string {
	b.guard.Lock()
	defer b.guard.Unlock()
	return slices.Clone(b.asked)
}

// movingBase is a forge whose base may move: behind marks the heads that lack it, next is the head each update gives.
type movingBase struct {
	mu        sync.Mutex
	f         *fakeForge
	behind    map[string]bool
	next      map[string]string
	updateErr error
	behindErr error
	updates   []string
	ids       map[string]string // the merge commit the update of a head names
	held      map[string]heldRead
}

// heldRead is a compare that closes in when it starts and answers once out is closed or its ctx ends.
type heldRead struct{ in, out chan struct{} }

// hold makes the next compare of head wait.
func (b *movingBase) hold(head string) heldRead {
	h := heldRead{in: make(chan struct{}), out: make(chan struct{})}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.held = map[string]heldRead{head: h}
	return h
}

func (b *movingBase) Behind(ctx context.Context, _ config.Project, _ int, head string) (int, error) {
	offLoop("BaseSync.Behind")
	b.mu.Lock()
	h, wait := b.held[head]
	delete(b.held, head)
	b.mu.Unlock()
	if wait {
		close(h.in)
		select {
		case <-h.out:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.behind[head] {
		return 1, nil
	}
	return 0, b.behindErr
}

func (b *movingBase) UpdateBranch(_ context.Context, _ config.Project, _ int, head string) (string, error) {
	offLoop("BaseSync.UpdateBranch")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.updates = append(b.updates, head)
	if b.updateErr != nil {
		return "", b.updateErr
	}
	if to := b.next[head]; to != "" {
		b.f.answer(headed(greenPR(), to))
	}
	return b.ids[head], nil
}

// moves marks heads as behind the base from now on.
func (b *movingBase) moves(heads ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, h := range heads {
		b.behind[h] = true
	}
}

func (b *movingBase) updated() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.updates)
}

type goRig struct {
	*mergeRig
	base *movingBase
	bw   *pureBranches
}

// newGoRig is a guarded PR at goH0 that holds the base; both catch-ups are pure merges.
func newGoRig(t *testing.T) *goRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Merge.ConflictRuns = 1
	r := prRig(t, cfg, headed(greenPR(), goH0))
	r.withOwner()
	r.f.files = []string{guardedMakefile}
	r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
	r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
	g := &goRig{mergeRig: r,
		base: &movingBase{f: r.f, behind: map[string]bool{}, next: map[string]string{goH0: goM1, goM1: goM2},
			ids: map[string]string{goH0: goM1, goM1: goM2}},
		bw: &pureBranches{parents: map[string]string{goM1: goH0, goM2: goM1}, errs: map[string]error{}}}
	r.branches, r.baseSync = g.bw, g.base
	return g
}

// asked starts the rig and waits for the first question.
func (g *goRig) asked() *goRig {
	g.t.Helper()
	g.start()
	g.report(g.startPR("a1", ""), donePR)
	g.untilAsked(1)
	return g
}

// untilAsked moves the clock from one gate read to the next until n questions of a1 were asked.
func (g *goRig) untilAsked(n int) {
	g.t.Helper()
	g.step(func() bool { return len(g.events("a1", model.EventQuestionAsked)) >= n })
}

func (g *goRig) step(done func() bool) {
	g.t.Helper()
	const reads = 50
	for range reads {
		g.noBackground()
		if done() {
			return
		}
		if due, ok := g.timers("a1")[gate.TimerRetry]; ok {
			if wait := due.Sub(g.clk.Now()); wait > 0 {
				g.advance(wait)
			}
		}
	}
	g.t.Fatalf("a1 = %s after %d gate reads; detail %q", g.task("a1").State, reads, g.lastDetail("a1"))
}

// answerGo answers the open question with Go.
func (g *goRig) answerGo() {
	g.t.Helper()
	if _, err := g.owner().Answer(g.t.Context(), "a1", "1", owner.Ref{}); err != nil {
		g.t.Fatal(err)
	}
}

// asksAgainFor waits for the second question and checks that it is for head, that nothing merged and that the go
// ended naming why.
func (g *goRig) asksAgainFor(head, why string) {
	g.t.Helper()
	g.untilAsked(2)
	g.noMerge()
	if got := g.m.boundHeads(); len(got) != 0 {
		g.t.Errorf("merge calls = %q, want none", got)
	}
	if n := len(g.events("a1", model.EventQuestionAsked)); n != 2 {
		g.t.Errorf("questions asked = %d, want 2", n)
	}
	if qs := g.gatedQuestions(); len(qs) != 1 || qs[0].Head != head {
		g.t.Errorf("open questions = %+v, want one for head %s", qs, head)
	}
	if got := g.events("a1", model.EventGoEnded); len(got) != 1 || !strings.Contains(got[0], why) {
		g.t.Errorf("go_ended = %q, want one naming %q", got, why)
	}
	if got := g.events("a1", model.EventGoCarried); len(got) != 0 {
		g.t.Errorf("go_carried = %q, want none", got)
	}
}

// see SCENARIOS MG-43
func TestGoEndsOnAnythingButAPureCatchUp(t *testing.T) {
	parallel(t)
	notPure := func(why string) error { return fmt.Errorf("%w: %s", ErrNotPure, why) }
	for _, tc := range []struct {
		name string
		err  error
		why  string
	}{
		{"a_hand_edit_in_the_merge_commit", notPure("holds changes a fresh merge does not"), "holds changes"},
		{"parents_that_conflict", notPure("h0 and b1 conflict"), "conflict"},
		{"a_second_parent_that_is_not_on_the_base", notPure("second parent b1 is not on origin/main"), "not on origin/main"},
		{"an_unreadable_merge-tree", errors.New("git merge-tree: exit 129"), "unreadable: git merge-tree"},
	} {
		t.Run("MG-43_"+tc.name+"_ends_the_go_and_asks_again", func(t *testing.T) {
			g := newGoRig(t)
			g.bw.errs[goM1] = tc.err
			g.asked()
			g.base.moves(goH0)
			g.answerGo()
			g.asksAgainFor(goM1, tc.why)
			if diff := cmp.Diff([]string{goH0}, g.base.updated()); diff != "" {
				t.Errorf("branch updates (-want +got):\n%s", diff)
			}
		})
	}

	t.Run("MG-43_a_worker_commit_on_top_of_the_catch-up_ends_the_go_and_asks_again", func(t *testing.T) {
		g := newGoRig(t)
		g.base.next[goH0] = "w1"
		g.bw.errs["w1"] = notPure("w1 is no merge of two parents")
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor("w1", "fanind did not make commit w1")
	})

	t.Run("MG-43_a_pure_merge_the_forge_named_no_commit_for_ends_the_go_and_asks_again", func(t *testing.T) {
		g := newGoRig(t)
		g.base.ids = nil
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor(goM1, "fanind did not make commit "+goM1)
	})

	t.Run("MG-43_another_pure_merge_on_the_go's_head_than_the_one_fanind_made_ends_the_go", func(t *testing.T) {
		g := newGoRig(t)
		g.base.next[goH0] = "x1"
		g.bw.parents["x1"] = goH0
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor("x1", "fanind did not make commit x1")
	})

	t.Run("MG-43_a_restart_between_the_catch-up_and_its_judgement_ends_the_go_and_asks_again", func(t *testing.T) {
		g := newGoRig(t)
		g.base.next = map[string]string{}
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.step(func() bool { return len(g.base.updated()) == 1 })
		g.stop()
		g.f.answer(headed(greenPR(), goM1))
		g.reopen()
		g.withOwner()
		g.start()
		g.asksAgainFor(goM1, "fanind did not make commit "+goM1)
	})

	t.Run("MG-43_a_draft_ends_the_go_carried_to_it_and_asks_again", func(t *testing.T) {
		g := newGoRig(t)
		g.base.next = map[string]string{}
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.step(func() bool { return len(g.base.updated()) == 1 })
		draft := headed(greenPR(), goM1)
		draft.Draft = true
		g.f.answer(draft)
		g.untilAsked(2)
		g.noMerge()
		if qs := g.gatedQuestions(); len(qs) != 1 || qs[0].Head != goM1 {
			t.Errorf("open questions = %+v, want one for head %s", qs, goM1)
		}
		if diff := cmp.Diff([]string{"go for m1 ended: the PR is a draft"}, g.events("a1", model.EventGoEnded)); diff != "" {
			t.Errorf("go_ended (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-43_a_conflicting_base_ends_the_go_and_a_fresh_run_merges_it", func(t *testing.T) {
		g := newGoRig(t)
		g.base.updateErr = fmt.Errorf("%w: merge conflict", forge.ErrNotMergeable)
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.until(g.runIn(RunID("a1", 2), model.RunWorking))
		g.f.answer(headed(greenPR(), "w1"))
		g.report(g.run(RunID("a1", 2)), donePR)
		g.asksAgainFor("w1", "conflicts with the branch")
	})
}

// see SCENARIOS MG-43
func TestGoCoversOnlyWhatItWasAskedFor(t *testing.T) {
	parallel(t)
	const list = ".fanin/owner-paths"
	// listed has the gate read the owner-path list, whose content is body.
	listed := func(g *goRig, body string) {
		g.f.mu.Lock()
		defer g.f.mu.Unlock()
		g.f.contents = map[string]string{list: body}
	}
	ownerRig := func(t *testing.T, body string) *goRig {
		g := newGoRig(t)
		g.gates = &fakeGates{forge: g.f, guard: []string{guardedMakefile}, ownerList: list}
		listed(g, body)
		return g
	}

	t.Run("MG-43_an_owner_path_the_base_added_after_the_go_ends_it_and_asks_again", func(t *testing.T) {
		g := ownerRig(t, "docs/other.md\n").asked()
		listed(g, "docs/other.md\n"+guardedMakefile+"\n")
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor(goM1, "did not cover: changes owner paths: "+guardedMakefile)
	})

	t.Run("MG-43_a_loosening_that_is_new_on_a_listed_path_ends_the_go_and_asks_again", func(t *testing.T) {
		g := ownerRig(t, guardedMakefile+"\n")
		patches := g.f.patches
		g.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: "@@ -1 +1 @@\n-# a\n+# b\n"}}
		g.asked()
		g.f.mu.Lock()
		g.f.patches = patches
		g.f.mu.Unlock()
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor(goM1, "did not cover: guarded file "+guardedMakefile)
	})

	t.Run("MG-43_a_finding_after_a_restart_that_forgot_what_was_asked_ends_the_go", func(t *testing.T) {
		g := newGoRig(t).asked()
		g.stop()
		g.reopen()
		g.withOwner()
		g.start()
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor(goM1, "no record of what it covered")
	})

	t.Run("MG-43_a_go_on_the_same_owner_path_and_loosening_is_carried", func(t *testing.T) {
		g := ownerRig(t, guardedMakefile+"\n").asked()
		g.base.moves(goH0, goM1)
		g.answerGo()
		g.step(g.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{goM2}, g.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
		if n := len(g.events("a1", model.EventQuestionAsked)); n != 1 {
			t.Errorf("questions asked = %d, want 1", n)
		}
	})
}

// see SCENARIOS MG-43
func TestUncoveredFindings(t *testing.T) {
	red := func(reasons ...string) gate.Result {
		return gate.Result{Verdict: gate.Red, Cause: gate.CauseOwner, Reasons: reasons}
	}
	noCI := gate.Result{Verdict: gate.NoCI}
	for _, tc := range []struct {
		name       string
		asked, now gate.Result
		why        goEnd
	}{
		{"a_green_head_needs_no_cover", gate.Result{}, gate.Result{Verdict: gate.Green}, ""},
		{"fewer_findings_are_covered", red("a", "b"), red("b"), ""},
		{"a_new_finding_is_not", red("a"), red("a", "b"), "it did not cover: b"},
		{"missing_CI_the_go_was_given_for_is_covered", noCI, noCI, ""},
		{"missing_CI_on_the_new_head_alone_is_not", red("a"), noCI, "it did not cover: no CI ran on the head"},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			s := &GateControl{covers: map[model.TaskID]goCover{"a1": {head: goH0, findings: ownerFindings(tc.asked)}}}
			if got := s.uncovered("a1", goH0, tc.now); got != tc.why {
				t.Errorf("uncovered = %q, want %q", got, tc.why)
			}
		})
	}
}

// see SCENARIOS MG-43
func TestGoCarriedAcrossPureCatchUps(t *testing.T) {
	parallel(t)
	merged := func(t *testing.T, g *goRig, head string, carried ...string) {
		t.Helper()
		g.step(g.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{head}, g.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
		if n := len(g.events("a1", model.EventQuestionAsked)); n != 1 {
			t.Errorf("questions asked = %d, want exactly 1", n)
		}
		if n := len(g.events("a1", model.EventOwnerGo)); n != 1 {
			t.Errorf("owner_go events = %d, want 1", n)
		}
		if diff := cmp.Diff(carried, g.events("a1", model.EventGoCarried)); diff != "" {
			t.Errorf("go_carried (-want +got):\n%s", diff)
		}
		if got := g.events("a1", model.EventGoEnded); len(got) != 0 {
			t.Errorf("go_ended = %q, want none", got)
		}
	}

	t.Run("MG-43_one_go_one_pure_catch-up_one_merge_and_exactly_one_question", func(t *testing.T) {
		g := newGoRig(t).asked()
		g.base.moves(goH0)
		g.answerGo()
		merged(t, g, goM1, "go carried from h0 to m1: pure merge of main")
	})

	t.Run("MG-43_two_catch-ups_in_a_row_are_judged_one_by_one", func(t *testing.T) {
		g := newGoRig(t).asked()
		g.base.moves(goH0, goM1)
		g.answerGo()
		merged(t, g, goM2, "go carried from h0 to m1: pure merge of main", "go carried from m1 to m2: pure merge of main")
		if diff := cmp.Diff([]string{goM1, goM2}, g.bw.judged()); diff != "" {
			t.Errorf("judged commits (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-43
func TestGoAskedOnACurrentHead(t *testing.T) {
	parallel(t)
	question := func(t *testing.T, g *goRig, head string, updates ...string) {
		t.Helper()
		if n := len(g.events("a1", model.EventQuestionAsked)); n != 1 {
			t.Errorf("questions asked = %d, want 1", n)
		}
		if qs := g.gatedQuestions(); len(qs) != 1 || qs[0].Head != head {
			t.Errorf("open questions = %+v, want one for head %s", qs, head)
		}
		if diff := cmp.Diff(updates, g.base.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
		g.noMerge()
	}

	t.Run("MG-43_a_head_behind_the_base_is_caught_up_before_the_question", func(t *testing.T) {
		g := newGoRig(t)
		g.base.moves(goH0)
		g.asked()
		question(t, g, goM1, goH0)
		g.answerGo()
		g.step(g.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{goM1}, g.m.boundHeads()); diff != "" {
			t.Errorf("merged heads (-want +got):\n%s", diff)
		}
	})

	t.Run("MG-43_a_base_that_moves_again_during_the_catch-up_does_not_keep_the_question_back", func(t *testing.T) {
		g := newGoRig(t)
		g.base.moves(goH0, goM1)
		g.asked()
		question(t, g, goM1, goH0)
	})

	t.Run("MG-43_an_uncheckable_catch-up_is_logged_and_the_branch_updated_again", func(t *testing.T) {
		g := newGoRig(t)
		g.bw.errs[goM1] = errCompare
		g.base.moves(goH0, goM1)
		g.asked()
		question(t, g, goM2, goH0, goM1)
		if log := g.logs.String(); !strings.Contains(log, "catch-up not checked") || !strings.Contains(log, errCompare.Error()) {
			t.Error("the log does not name the failed check of the catch-up")
		}
	})

	t.Run("MG-43_an_update_without_effect_does_not_keep_the_question_back", func(t *testing.T) {
		g := newGoRig(t)
		g.base.next = map[string]string{}
		g.base.moves(goH0)
		g.asked()
		question(t, g, goH0, goH0)
	})

	t.Run("MG-43_an_unreadable_compare_still_asks", func(t *testing.T) {
		g := newGoRig(t)
		g.base.behindErr = errCompare
		g.asked()
		question(t, g, goH0)
	})

	t.Run("MG-43_a_refused_update_still_asks", func(t *testing.T) {
		g := newGoRig(t)
		g.base.updateErr = errCompare
		g.base.moves(goH0)
		g.asked()
		question(t, g, goH0, goH0)
	})

	t.Run("MG-43_a_conflicting_base_starts_a_fresh_run_instead_of_a_question", func(t *testing.T) {
		g := newGoRig(t)
		g.base.updateErr = fmt.Errorf("%w: merge conflict", forge.ErrNotMergeable)
		g.base.moves(goH0)
		g.start()
		g.report(g.startPR("a1", ""), donePR)
		g.until(g.runIn(RunID("a1", 2), model.RunWorking))
		if n := len(g.events("a1", model.EventQuestionAsked)); n != 0 {
			t.Errorf("questions asked = %d, want none", n)
		}
	})

	t.Run("MG-43_a_head_that_moved_before_the_update_is_gated_again", func(t *testing.T) {
		g := newGoRig(t)
		g.base.updateErr = fmt.Errorf("%w: expected head sha", forge.ErrHeadMoved)
		g.base.moves(goH0)
		g.start()
		g.report(g.startPR("a1", ""), donePR)
		g.step(func() bool { return len(g.base.updated()) == 1 })
		g.f.answer(headed(greenPR(), "w1"))
		g.untilAsked(1)
		question(t, g, "w1", goH0)
	})

	t.Run("MG-43_merge.policy_go_is_ready_only_on_the_caught-up_head", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.f.prs = []forge.PR{headed(greenPR(), goH0)}
		g := &goRig{mergeRig: r, base: &movingBase{f: r.f, behind: map[string]bool{goH0: true},
			next: map[string]string{goH0: goM1}, ids: map[string]string{goH0: goM1}}, bw: &pureBranches{parents: map[string]string{goM1: goH0}}}
		r.branches, r.baseSync = g.bw, g.base
		g.start()
		g.report(g.startPR("a1", ""), donePR)
		g.step(func() bool { return len(g.events("a1", model.EventGateVerdict)) > 0 })
		if v := g.greenVerdictOf("a1"); v.Head != goM1 || !v.Ready {
			t.Errorf("verdict = %+v, want ready on %s", v, goM1)
		}
		g.noMerge()
	})
}

// see SCENARIOS MG-43
func TestAnalysisGoAskedOnACurrentHead(t *testing.T) {
	parallel(t)
	t.Run("MG-43_an_analysis_PR_behind_the_base_is_ready_only_on_the_caught-up_head", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.f.prs = []forge.PR{headed(greenPR(), goH0)}
		base := &movingBase{f: r.f, behind: map[string]bool{goH0: true}, next: map[string]string{goH0: goM1}}
		g := &goRig{mergeRig: r, base: base, bw: &pureBranches{parents: map[string]string{goM1: goH0}}}
		r.branches, r.baseSync = g.bw, base
		g.start()
		g.report(g.startAnalysis("a1"), donePR)
		g.step(func() bool { return len(g.events("a1", model.EventGateVerdict)) > 0 })
		if v := g.greenVerdictOf("a1"); v.Head != goM1 || !v.Ready {
			t.Errorf("verdict = %+v, want ready on %s", v, goM1)
		}
		g.noMerge()
	})
}

// see SCENARIOS MG-43
func TestGoCrosses(t *testing.T) {
	ownMade := []string{goM1}
	for _, tc := range []struct {
		name     string
		branches BranchWork
		noTask   bool
		kind     string
		made     []string
		want     string
	}{
		{name: "a_merge_fanind_made", made: ownMade},
		{name: "nothing_fanind_made", want: "fanind did not make commit m1"},
		{name: "branch_work_that_cannot_judge", branches: &fakeBranchWork{}, made: ownMade, want: "cannot check"},
		{name: "an_unreadable_task", noTask: true, made: ownMade, want: "unreadable: "},
		{name: "a_task_without_a_worktree", kind: kindOC, made: ownMade, want: "no worktree to check"},
	} {
		t.Run("MG-43_"+tc.name, func(t *testing.T) {
			clk := clock.NewManual(epoch)
			st := closedStore(t, clk)
			if !tc.noTask {
				st = carryStore(t, clk)
			}
			if tc.branches == nil {
				tc.branches = &pureBranches{parents: map[string]string{goM1: goH0}}
			}
			s := &Scheduler{d: Deps{Store: st, Branches: tc.branches}}
			got := s.goCrosses(t.Context(), config.Project{Name: projAlpha, Path: pathAlpha, WorkerKind: tc.kind},
				model.Run{ID: "r1", TaskID: "a1"}, goH0, goM1, tc.made)
			if (tc.want == "") != (got == "") || !strings.Contains(string(got), tc.want) {
				t.Errorf("goCrosses = %q, want %q", got, tc.want)
			}
		})
	}
}

// see SCENARIOS MG-43
func TestGoOfAGivenUpMergeIsNotCarried(t *testing.T) {
	parallel(t)
	t.Run("MG-43_a_go_whose_merge_was_given_up_is_not_carried", func(t *testing.T) {
		g := newGoRig(t).asked()
		p, run := config.Project{}, g.run(RunID("a1", 1))
		g.onLoop(func(ctx context.Context) {
			p = g.alpha()
			g.s.goHead["a1"] = goH0
			g.s.madeMerge("a1", goM1)
			if err := g.s.settleGo(ctx, p, run, gate.Result{Head: goM1}, func(context.Context) error { return nil }); err != nil {
				t.Error(err)
			}
		})
		g.step(func() bool { return len(g.events("a1", model.EventGoEnded)) == 1 })
		if got := g.events("a1", model.EventGoEnded)[0]; !strings.Contains(got, "given up") {
			t.Errorf("go_ended = %q, want it naming the given up merge", got)
		}
	})
}

// see SCENARIOS MG-43
func TestTidyMergeIsRemembered(t *testing.T) {
	parallel(t)
	t.Run("MG-43_the_catch-up_before_a_review_is_known_as_fanind's_own_merge", func(t *testing.T) {
		r, _ := reviewRig(t, mergeConfig(), noReviewPR(headFirst), greenAt(headPushed))
		var made []string
		r.hygiene = &scriptHygiene{reps: []hygiene.Report{{}, {Merged: true, Commit: headPushed}, {}}, onCall: func(n int) {
			switch n {
			case 2:
				r.f.answer(noReviewPR(headPushed))
			case 3:
				made = slices.Clone(r.s.made["a1"])
			}
		}}
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headPushed}, made); diff != "" {
			t.Errorf("own merges (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-43
func TestGoSettledOnlyByTheLatestStep(t *testing.T) {
	parallel(t)
	t.Run("MG-43_an_answer_a_later_step_overtook_takes_no_step", func(t *testing.T) {
		g := newGoRig(t).asked()
		run := g.run(RunID("a1", 1))
		var first, second int
		g.onLoop(func(ctx context.Context) {
			p := g.alpha()
			g.s.goHead["a1"] = goH0
			for _, n := range []*int{&first, &second} {
				if err := g.s.settleGo(ctx, p, run, gate.Result{Head: goM1}, func(context.Context) error { *n++; return nil }); err != nil {
					t.Error(err)
				}
			}
		})
		g.step(func() bool { return len(g.events("a1", model.EventGoEnded)) > 0 })
		g.onLoop(func(context.Context) {
			if first != 0 || second != 1 {
				t.Errorf("steps taken = %d of the first, %d of the second; want 0 and 1", first, second)
			}
		})
	})

	t.Run("MG-43_a_catch-up_a_later_step_overtook_is_remembered_but_asks_nothing", func(t *testing.T) {
		g := newGoRig(t).asked()
		run := g.run(RunID("a1", 1))
		g.base.next = map[string]string{}
		g.base.moves(goH0)
		g.onLoop(func(ctx context.Context) {
			p := g.alpha()
			if err := g.s.askCurrent(ctx, p, run, prNumber, goH0, func(context.Context) error {
				t.Error("the overtaken step asked")
				return nil
			}); err != nil {
				t.Error(err)
			}
			g.s.busy["a1"] = turnRunning
		})
		g.until(func() bool { return len(g.base.updated()) == 1 })
		g.onLoopUntil(func() bool { return slices.Contains(g.s.made["a1"], goM1) })
		g.onLoop(func(context.Context) {
			delete(g.s.busy, "a1")
			if got := g.s.caughtUp["a1"]; got != "" {
				t.Errorf("caught up head = %q, want none for an overtaken step", got)
			}
		})
	})
}

// see SCENARIOS MG-43
func TestGoCheckOvertakenOrCutOff(t *testing.T) {
	parallel(t)
	t.Run("MG-43_a_restart_during_the_check_before_a_later_question_still_asks", func(t *testing.T) {
		g := newGoRig(t).asked()
		check := g.base.hold("w1")
		g.f.answer(headed(greenPR(), "w1"))
		g.advance(ReconcileEvery)
		g.await(check.in)
		g.stop()
		g.reopen()
		g.withOwner()
		g.start()
		g.untilAsked(2)
		if qs := g.gatedQuestions(); len(qs) != 1 || qs[0].Head != "w1" {
			t.Errorf("open questions = %+v, want one for head w1", qs)
		}
		g.noMerge()
	})

	t.Run("MG-43_a_newer_gate_turn_without_a_step_of_its_own_voids_the_pending_answer", func(t *testing.T) {
		g := newGoRig(t).asked()
		run, check := g.run(RunID("a1", 1)), g.base.hold(goH0)
		verdicts := len(g.events("a1", model.EventGateVerdict))
		g.onLoop(func(ctx context.Context) {
			if err := g.s.askCurrent(ctx, g.alpha(), run, prNumber, goH0, func(context.Context) error {
				t.Error("the overtaken step asked")
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
		g.await(check.in)
		g.onLoop(func(ctx context.Context) {
			g.s.d.BaseSync = nil
			if err := g.s.gateTurn(ctx, g.alpha(), run, prNumber); err != nil {
				t.Error(err)
			}
		})
		g.until(func() bool { return len(g.events("a1", model.EventGateVerdict)) > verdicts })
		close(check.out)
		g.noBackground()
	})

	t.Run("MG-43_a_step_that_fails_leaves_the_task_a_gate_wait", func(t *testing.T) {
		g := newGoRig(t).asked()
		run := g.run(RunID("a1", 1))
		g.onLoop(func(ctx context.Context) {
			if err := g.s.askCurrent(ctx, g.alpha(), run, prNumber, goH0, func(context.Context) error {
				return errCompare
			}); err != nil {
				t.Error(err)
			}
		})
		g.noBackground()
		g.onLoop(func(context.Context) {
			if _, waits := g.s.gates["a1"]; !waits {
				t.Error("a1 has no gate wait, so nothing reads its gate again")
			}
		})
	})

	t.Run("MG-43_a_later_question_gets_a_catch-up_of_its_own", func(t *testing.T) {
		g := newGoRig(t)
		g.base.moves(goH0, goM1)
		g.asked()
		run := g.run(RunID("a1", 1))
		g.onLoop(func(ctx context.Context) {
			if err := g.s.gateTurn(ctx, g.alpha(), run, prNumber); err != nil {
				t.Error(err)
			}
		})
		g.step(func() bool { qs := g.gatedQuestions(); return len(qs) == 1 && qs[0].Head == goM2 })
		if diff := cmp.Diff([]string{goH0, goM1}, g.base.updated()); diff != "" {
			t.Errorf("branch updates (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-43
func TestGoStaysWhenItsEventIsNotStored(t *testing.T) {
	parallel(t)
	t.Run("MG-43_a_go_whose_event_the_store_refuses_is_neither_moved_nor_dropped", func(t *testing.T) {
		g := newGoRig(t).asked()
		run := g.run(RunID("a1", 1))
		g.onLoop(func(ctx context.Context) {
			p := g.alpha()
			dead, cancel := context.WithCancel(ctx)
			cancel()
			g.s.goHead["a1"], g.s.goAgain["a1"] = goH0, true
			if err := g.s.carryGo(dead, p, run, goH0, goM1); err == nil {
				t.Error("carryGo = nil, want the store error")
			}
			if err := g.s.endGo(dead, p, run, goM1, "why"); err == nil {
				t.Error("endGo = nil, want the store error")
			}
			if err := g.s.draftEnd(dead, mergeJob{p: p, run: run, pr: prNumber, goHead: goH0}); err == nil {
				t.Error("draftEnd = nil, want the store error")
			}
			draft := gate.Result{Verdict: gate.Green, Head: goH0, Draft: true}
			if err := g.s.awaitGo(dead, p, run, model.GateVerdict{PR: prNumber}, draft, model.StopOther, "why"); err == nil {
				t.Error("awaitGo of a draft = nil, want the store error")
			}
			if g.s.goHead["a1"] != goH0 || !g.s.goAgain["a1"] {
				t.Errorf("go = %q, standing %v; want it unchanged", g.s.goHead["a1"], g.s.goAgain["a1"])
			}
			delete(g.s.goHead, "a1")
			delete(g.s.goAgain, "a1")
		})
	})
}
