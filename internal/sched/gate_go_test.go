package sched

import (
	"context"
	"errors"
	"fmt"
	"github.com/polandy/fanin/internal/gate"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const guardedMakefile = "Makefile"

var prRef = fmt.Sprintf("#%d", prNumber)

// greenVerdictOf returns the newest gate verdict of task id.
func (r *mergeRig) greenVerdictOf(id model.TaskID) model.GateVerdict {
	r.t.Helper()
	evs, err := r.st.Events(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type != model.EventGateVerdict {
			continue
		}
		v, err := model.ParseGateVerdict(evs[i].Detail, evs[i].At)
		if err != nil {
			r.t.Fatal(err)
		}
		return v
	}
	r.t.Fatalf("task %s has no gate verdict", id)
	return model.GateVerdict{}
}

// see SCENARIOS MG-14
func TestCIHoldRepoint(t *testing.T) {
	t.Run("MG-14_a_hold_re_pointed_to_the_task_of_its_held_merge_releases_that_merge", func(t *testing.T) {
		r := newMergeRig(t, mergeConfig())
		r.baseCI = &fakeBaseCI{answers: []forge.BranchHead{redBase()}}
		r.start()
		r.readyAll([]model.TaskID{"a1"}, prNumber)
		r.goMerge("a1")
		r.until(r.hasEvent("a1", model.EventMergeHeld))
		hs := r.holds()
		if len(hs) != 1 {
			t.Fatalf("holds = %+v, want one ci hold", hs)
		}
		if err := r.owner().SetCIHoldFix(t.Context(), hs[0].ID, "a1"); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
	})
}

// see SCENARIOS MG-15
func TestGuardLooseningNeedsGo(t *testing.T) {
	t.Run("MG-15_a_green_guard_loosening_is_ready_for_go_with_one_question_and_the_go_merges", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: "@@ -1 +1 @@\n-\tgo vet ./...\n"}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		v := r.greenVerdictOf("a1")
		if !v.Ready || v.State != model.VerdictGreen || !strings.Contains(v.Summary, guardedMakefile) {
			t.Errorf("verdict = %+v, want ready, green and naming %s", v, guardedMakefile)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want gating: go releases only a gating task", got)
		}
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		q := r.gatedQuestions()[0]
		if q.TaskID != "a1" || !strings.Contains(q.Question, prRef) ||
			!strings.Contains(q.Question, guardedMakefile) {
			t.Errorf("question = %+v, want one for a1 naming PR %s and %s", q, prRef, guardedMakefile)
		}
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open questions after the go = %d, want none", n)
		}
	})
}

// see SCENARIOS MG-15
func TestGuardLooseningWithoutOwner(t *testing.T) {
	t.Run("MG-15_without_an_owner_service_the_loosening_is_still_ready_for_go", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: "@@ -1 +1 @@\n-\tgo vet ./...\n"}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		run := r.startPR("a1", "")
		r.report(run, donePR)
		r.until(r.hasEvent("a1", model.EventGateVerdict))
		if v := r.greenVerdictOf("a1"); !v.Ready || v.State != model.VerdictGreen {
			t.Errorf("verdict = %+v, want green and ready", v)
		}
	})
}

// see SCENARIOS MG-16
func TestGreenGatingStuck(t *testing.T) {
	stuckRig := func(t *testing.T) *harness {
		t.Helper()
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.withOwner()
		h.seedOpenPR("a1", model.TaskGating)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			v := model.GateVerdict{State: model.VerdictGreen, PR: heldPR, Summary: "GREEN", At: h.clk.Now()}
			detail, err := v.Detail()
			if err != nil {
				return err
			}
			_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
				Detail: detail})
			return err
		})
		h.start()
		return h
	}
	t.Run("MG-16_a_gating_task_with_a_green_verdict_that_neither_merges_nor_waits_is_raised", func(t *testing.T) {
		h := stuckRig(t)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.gatedQuestions()) == 1 })
		q := h.gatedQuestions()[0]
		if q.TaskID != "a1" || !strings.Contains(q.Question, "#") || !strings.Contains(q.Question, "green") {
			t.Errorf("question = %+v, want one for a1 naming its green PR", q)
		}
		h.advance(2 * stallLimit)
		if n := len(h.gatedQuestions()); n != 1 {
			t.Errorf("stuck questions after more waiting = %d, want still one", n)
		}
	})
	t.Run("MG-16_a_green_verdict_inside_the_limit_asks_nothing", func(t *testing.T) {
		h := stuckRig(t)
		h.advance(stallLimit - time.Minute)
		if n := len(h.gatedQuestions()); n != 0 {
			t.Errorf("stuck questions = %d, want none inside loop_stall_after", n)
		}
	})
}

func (h *harness) gatedQuestions() []model.OwnerQuestion {
	h.t.Helper()
	var out []model.OwnerQuestion
	for _, q := range h.openQuestions() {
		if q.Kind == model.QuestionGated {
			out = append(out, q)
		}
	}
	return out
}

// bareReader is a gate reader that offers no diffs.
type bareReader struct{ gate.Reader }

// see SCENARIOS MG-15
func TestHeadReaderPatches(t *testing.T) {
	t.Run("MG-15_the_head_reader_forwards_diffs_of_a_forge_that_has_them", func(t *testing.T) {
		f := &fakeForge{patches: []forge.FilePatch{{Path: guardedMakefile}}}
		got, err := (&headReader{Reader: f}).Patches(t.Context(), repoAlpha, prNumber)
		if err != nil || len(got) != 1 || got[0].Path != guardedMakefile {
			t.Errorf("Patches = %v, %v; want the forge's one patch", got, err)
		}
	})
	t.Run("MG-15_a_forge_without_diffs_is_unreadable_never_a_pass", func(t *testing.T) {
		_, err := (&headReader{Reader: bareReader{}}).Patches(t.Context(), repoAlpha, prNumber)
		if !errors.Is(err, gate.ErrUnreadable) {
			t.Errorf("Patches error = %v, want gate.ErrUnreadable", err)
		}
	})
}
