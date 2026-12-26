package sched

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// unknownPR is greenPR whose mergeable state the forge has not computed yet, as right after another merge.
func unknownPR() forge.PR {
	pr := greenPR()
	pr.Mergeable = forge.MergeableUnknown
	return pr
}

func draftPR() forge.PR {
	pr := greenPR()
	pr.Draft = true
	return pr
}

// goPendingRig is a PR rig whose a1 got the go for a guarded diff and whose merge, waiting for the lock, re-read
// the gate as pending.
func goPendingRig(t *testing.T) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	r := prRig(t, cfg)
	r.withOwner()
	r.f.files = []string{guardedMakefile}
	r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
	r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
	r.start()
	r.readyPR()
	r.until(func() bool { return len(r.gatedQuestions()) == 1 })
	r.ghostLock()
	if _, err := r.owner().Answer(t.Context(), "a1", "1", owner.Ref{}); err != nil {
		t.Fatal(err)
	}
	r.await(r.waits)
	r.f.answer(unknownPR())
	r.releaseGhost()
	r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok })
	r.noBackground()
	r.noMerge()
	return r
}

// readAgain lets the pending gate read once more.
func (r *mergeRig) readAgain() {
	r.t.Helper()
	r.clk.Advance(lockWait / 2)
}

// asksAgain waits for the second gated question of a1 and checks that nothing merged.
func (r *mergeRig) asksAgain() model.OwnerQuestion {
	r.t.Helper()
	r.until(func() bool { return len(r.gatedQuestions()) == 1 })
	r.noBackground()
	r.noMerge()
	if n := len(r.events("a1", model.EventQuestionAsked)); n != 2 {
		r.t.Errorf("questions asked = %d, want 2: the first and one for the new state", n)
	}
	return r.gatedQuestions()[0]
}

// mergedOnce waits until a1 is done and checks one merge, one question and one go.
func (r *mergeRig) mergedOnce() {
	r.t.Helper()
	done := r.taskIn("a1", model.TaskDone)
	r.until(func() bool { return done() || len(r.events("a1", model.EventQuestionAsked)) > 1 })
	if n := len(r.events("a1", model.EventQuestionAsked)); n != 1 {
		r.t.Fatalf("questions asked = %d, want only the first", n)
	}
	if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
		r.t.Errorf("merges (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{greenPR().HeadSHA}, r.m.boundHeads()); diff != "" {
		r.t.Errorf("merged heads (-want +got):\n%s", diff)
	}
	if n := len(r.events("a1", model.EventOwnerGo)); n != 1 {
		r.t.Errorf("owner_go events = %d, want 1", n)
	}
}

// see SCENARIOS MG-39
func TestGoSurvivesPendingReRead(t *testing.T) {
	parallel(t)
	t.Run("MG-39_a_pending_re-gate_and_a_final_read_of_the_same_head_merge_on_the_given_go", func(t *testing.T) {
		r := goPendingRig(t)
		r.f.answer(greenPR())
		r.readAgain()
		r.mergedOnce()
	})
	t.Run("MG-39_a_head_moved_meanwhile_asks_once_for_the_new_head", func(t *testing.T) {
		r := goPendingRig(t)
		r.f.answer(movedPR())
		r.readAgain()
		if q := r.asksAgain(); q.Head != movedHead {
			t.Errorf("question head = %q, want %s", q.Head, movedHead)
		}
	})
	t.Run("MG-39_the_same_head_as_a_draft_asks_naming_the_draft", func(t *testing.T) {
		r := goPendingRig(t)
		r.f.mu.Lock()
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: "@@ -1 +1 @@\n-# a\n+# b\n"}}
		r.f.mu.Unlock()
		r.f.answer(draftPR())
		r.readAgain()
		if q := r.asksAgain(); !strings.Contains(q.Question, DraftNote) {
			t.Errorf("question = %q, want it naming the draft", q.Question)
		}
		ended := []string{"go for " + greenPR().HeadSHA + " ended: the PR is a draft"}
		if diff := cmp.Diff(ended, r.events("a1", model.EventGoEnded)); diff != "" {
			t.Errorf("go_ended (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-39_a_guarded_diff_of_a_draft_merges_nothing_and_asks_once", func(t *testing.T) {
		r := goPendingRig(t)
		r.f.answer(draftPR())
		r.readAgain()
		r.asksAgain()
	})
	t.Run("MG-39_the_go_survives_a_restart_between_the_pending_and_the_final_read", func(t *testing.T) {
		r := goPendingRig(t)
		r.stop()
		r.f.answer(greenPR())
		r.reopen()
		r.withOwner()
		r.start()
		r.readAgain()
		r.mergedOnce()
	})
	t.Run("MG-39_a_standing_go_without_a_go_for_this_head_asks", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		run := r.startPR("a1", "")
		r.onLoop(func(context.Context) { r.s.goAgain["a1"] = true })
		r.report(run, donePR)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		r.noBackground()
		r.noMerge()
	})
}
