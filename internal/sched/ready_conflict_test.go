package sched

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
)

// mergesPR is the PR of the task that merges while a1's PR waits for the go.
const mergesPR = prNumber + 1

// guarded makes the PR diff loosen a guard, so its green gate needs the owner's go, or touch nothing.
func (r *mergeRig) guarded(on bool) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.f.files, r.f.patches = nil, nil
	if on {
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
	}
}

// waitingRig is a PR rig whose a1 is ready for go with one open gated question; others work beside it.
func waitingRig(t *testing.T, edit func(*mergeRig), others ...model.TaskID) (*mergeRig, model.Run) {
	t.Helper()
	r := prRig(t, mergeConfig())
	r.withOwner()
	r.guarded(true)
	r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
	if edit != nil {
		edit(r)
	}
	r.start()
	run := r.startPR("a1", "")
	for _, id := range others {
		r.startPR(id, "")
	}
	r.report(run, donePR)
	r.until(func() bool { return len(r.gatedQuestions()) == 1 })
	r.noBackground()
	return r, run
}

// keepsQuestion runs one reconcile pass and checks that it read the PR at least reads times and left question q,
// the ready verdict and the worker alone.
func (r *mergeRig) keepsQuestion(q model.OwnerQuestion, reads int) {
	r.t.Helper()
	before := r.f.prCalls()
	r.advance(ReconcileEvery)
	r.noBackground()
	if got := r.f.prCalls() - before; got != reads {
		r.t.Errorf("forge reads of the pass = %d, want %d", got, reads)
	}
	if qs := r.gatedQuestions(); len(qs) != 1 || qs[0].ID != q.ID {
		r.t.Errorf("gated questions = %+v, want only the first one %s", qs, q.ID)
	}
	if v := r.greenVerdictOf("a1"); !v.Ready || v.State != model.VerdictGreen {
		r.t.Errorf("verdict = %+v, want still ready and green", v)
	}
	if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
		r.t.Errorf("nudges = %q, want none", n)
	}
	r.noMerge()
}

// conflictNudged waits for the conflict nudge of run and checks that a1 left ready for go with no question open.
func (r *mergeRig) conflictNudged(run model.Run) {
	r.t.Helper()
	r.noBackground()
	if len(r.rt.sent(run.Worker.Agent)) == 0 {
		r.t.Fatalf("no nudge for the conflict; gated questions = %+v", r.gatedQuestions())
	}
	if text := r.nudgedWith(run, 1); !strings.Contains(text, "origin/main") || !strings.Contains(text, "CONFLICTING") {
		r.t.Errorf("nudge = %q, want merge origin/main and the conflict", text)
	}
	r.until(r.taskIn("a1", model.TaskRunning))
	r.noBackground()
	if diff := cmp.Diff([]string{string(prompt.NudgeConflict)}, r.events("a1", model.EventWorkerNudged)); diff != "" {
		r.t.Errorf("nudges (-want +got):\n%s", diff)
	}
	if qs := r.gatedQuestions(); len(qs) != 0 {
		r.t.Errorf("gated questions = %+v, want none", qs)
	}
	if v := r.greenVerdictOf("a1"); v.Ready || v.State != model.VerdictRed || v.Reason != model.ReasonConflict {
		r.t.Errorf("verdict = %+v, want red for the conflict", v)
	}
	if got := r.run(run.ID).Budget.FixRounds; got != 1 {
		r.t.Errorf("fix rounds = %d, want the nudge taken from the fix budget", got)
	}
}

// see SCENARIOS CF-7
func TestReadyPRConflicts(t *testing.T) {
	t.Run("CF-7_another_merge_that_makes_the_waiting_PR_conflict_closes_its_question_and_nudges_once", func(t *testing.T) {
		r, run := waitingRig(t, nil, "a2")
		r.guarded(false)
		other := headed(greenPR(), "other1")
		other.Number, other.HeadBranch = mergesPR, "feat/other"
		r.f.answerFor(other)
		r.f.answerFor(conflictPR())
		r.report(r.run(RunID("a2", 1)), model.Result{Kind: model.ResultDonePR, PR: mergesPR})
		r.until(r.taskIn("a2", model.TaskDone))
		r.conflictNudged(run)

		r.guarded(true)
		r.f.answerFor(headed(greenPR(), movedHead))
		r.advance(ReconcileEvery)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if q := r.gatedQuestions()[0]; q.Head != movedHead {
			t.Errorf("new question head = %q, want %s", q.Head, movedHead)
		}
		r.noBackground()
		for _, h := range r.m.boundHeads() {
			if h == greenPR().HeadSHA || h == movedHead {
				t.Errorf("merged head %s without a go", h)
			}
		}
		if _, err := r.owner().Answer(t.Context(), "a1", "1", owner.Ref{}); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if hs := r.m.boundHeads(); hs[len(hs)-1] != movedHead {
			t.Errorf("merged heads = %v, want the last one %s", hs, movedHead)
		}
	})

	t.Run("CF-7_a_conflict_without_a_merge_of_fanind_is_found_by_the_reconcile_pass", func(t *testing.T) {
		r, run := waitingRig(t, nil)
		r.f.answer(conflictPR())
		r.advance(ReconcileEvery)
		r.conflictNudged(run)
		r.noMerge()
	})

	t.Run("CF-7_UNKNOWN_then_MERGEABLE_keeps_the_same_question", func(t *testing.T) {
		r, _ := waitingRig(t, nil)
		q := r.gatedQuestions()[0]
		r.f.answer(unknownPR())
		r.keepsQuestion(q, 1)
		r.f.answer(greenPR())
		r.keepsQuestion(q, 1)
	})

	t.Run("CF-7_a_PR_that_is_only_behind_its_base_keeps_its_question", func(t *testing.T) {
		r, _ := waitingRig(t, nil)
		r.f.mu.Lock()
		r.f.behind = 3
		r.f.mu.Unlock()
		r.keepsQuestion(r.gatedQuestions()[0], 1)
	})

	t.Run("CF-7_an_unreadable_forge_keeps_the_question", func(t *testing.T) {
		r, _ := waitingRig(t, nil)
		r.f.mu.Lock()
		r.f.prs, r.f.errs, r.f.reads = nil, []error{errors.New("forge down")}, 0
		r.f.mu.Unlock()
		r.keepsQuestion(r.gatedQuestions()[0], 1)
	})

	t.Run("CF-7_a_CONFLICTING_the_second_read_does_not_confirm_keeps_the_question", func(t *testing.T) {
		r, _ := waitingRig(t, nil)
		r.f.answer(conflictPR(), unknownPR())
		r.keepsQuestion(r.gatedQuestions()[0], 2)
	})

	t.Run("CF-7_a_second_read_that_fails_keeps_the_question", func(t *testing.T) {
		r, _ := waitingRig(t, nil)
		r.f.mu.Lock()
		r.f.prs, r.f.errs, r.f.reads = []forge.PR{conflictPR(), conflictPR()}, []error{nil, errors.New("forge down")}, 0
		r.f.mu.Unlock()
		r.keepsQuestion(r.gatedQuestions()[0], 2)
	})

	t.Run("CF-7_a_branch_that_already_holds_the_base_keeps_the_question", func(t *testing.T) {
		r, _ := waitingRig(t, func(r *mergeRig) { r.branches = &containingBranches{} })
		r.f.answer(conflictPR())
		r.keepsQuestion(r.gatedQuestions()[0], 2)
	})
}
