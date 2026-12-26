package sched

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// earlyGoRig is a PR rig whose a1 is gating on greenPR's head with a red review verdict and a pending gate read, no
// ready verdict yet. guarded makes the PR loosen a guarded file.
func earlyGoRig(t *testing.T, guarded bool) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
	cfg.Projects[0].Merge.Policy = config.MergePolicyGo
	r := prRig(t, cfg)
	r.withOwner()
	r.f.files = []string{codeFile}
	gates := &fakeGates{forge: r.f}
	if guarded {
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		gates.guard = []string{guardedMakefile}
	}
	r.gates = gates
	r.f.answer(reviewRedPR())
	r.start()
	run := r.readyPR()
	r.until(r.taskIn("a1", model.TaskRunning))
	r.f.answer(pendingPR())
	r.report(run, donePR)
	r.until(func() bool { _, ok := r.timers("a1")[gate.TimerWait]; return ok && r.taskIn("a1", model.TaskGating)() })
	r.noBackground()
	return r
}

// approveGo gives the go for a1 in the confirm session.
func (r *mergeRig) approveGo() {
	r.t.Helper()
	if err := r.sessionGo(r.t.Context(), "a1"); err != nil {
		r.t.Fatal(err)
	}
}

// asksOnce waits for the one gated question of a1 on greenPR's head and checks that nothing merged.
func (r *mergeRig) asksOnce() {
	r.t.Helper()
	r.until(func() bool { return len(r.gatedQuestions()) == 1 })
	r.noBackground()
	r.noMerge()
	if q := r.gatedQuestions()[0]; q.Head != greenPR().HeadSHA {
		r.t.Errorf("question head = %q, want %s", q.Head, greenPR().HeadSHA)
	}
	if n := len(r.events("a1", model.EventQuestionAsked)); n != 1 {
		r.t.Errorf("questions asked = %d, want 1", n)
	}
}

// see SCENARIOS MG-51
func TestEarlyGoCoversNoOwnerFinding(t *testing.T) {
	parallel(t)
	merges := []string{merged42, hooked42}
	mergesOnANewGo := func(t *testing.T, r *mergeRig) {
		t.Helper()
		r.asksOnce()
		r.approveGo()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges after the go on the ready verdict (-want +got):\n%s", diff)
		}
	}
	t.Run("MG-51_a_guard_loosening_that_turns_green_after_the_go_asks_and_merges_on_the_new_go", func(t *testing.T) {
		r := earlyGoRig(t, true)
		r.approveGo()
		r.quiet()
		r.noBackground()
		r.f.answer(greenPR())
		r.readAgain()
		mergesOnANewGo(t, r)
	})
	t.Run("MG-51_a_guard_loosening_the_re-gate_of_the_go_finds_green_asks_and_merges_on_the_new_go", func(t *testing.T) {
		r := earlyGoRig(t, true)
		r.f.answer(greenPR())
		r.approveGo()
		mergesOnANewGo(t, r)
	})
	t.Run("MG-51_the_go_covers_nothing_after_a_restart_either", func(t *testing.T) {
		r := earlyGoRig(t, true)
		r.approveGo()
		r.quiet()
		r.noBackground()
		r.stop()
		r.f.answer(greenPR())
		r.reopen()
		r.withOwner()
		r.start()
		r.readAgain()
		mergesOnANewGo(t, r)
	})
	t.Run("MG-51_a_PR_without_an_owner_finding_merges_on_the_early_go", func(t *testing.T) {
		r := earlyGoRig(t, false)
		r.approveGo()
		r.quiet()
		r.noBackground()
		r.f.answer(greenPR())
		r.readAgain()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if n := len(r.events("a1", model.EventQuestionAsked)); n != 0 {
			t.Errorf("questions asked = %d, want none", n)
		}
	})
}
