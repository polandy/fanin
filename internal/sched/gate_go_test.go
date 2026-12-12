package sched

import (
	"context"
	"errors"
	"fmt"
	"github.com/polandy/fanin/internal/gate"
	"log/slog"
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
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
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
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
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

// see SCENARIOS MG-16
func TestWaitsOnSomething(t *testing.T) {
	const id model.TaskID = "a1"
	h := newHarness(t, mergeConfig())
	s := &Scheduler{d: Deps{Store: h.st}, busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{},
		slotWaits: map[model.TaskID]*slotWait{}}
	tests := []struct {
		name  string
		setup func()
		armed map[model.TaskID]bool
		want  bool
	}{
		{"MG-16_an_idle_task_with_nothing_pending_waits_on_nothing", func() {}, nil, false},
		{"MG-16_a_worker_turn_moves_it_on", func() { s.busy[id] = turnRunning }, nil, true},
		{"MG-16_an_armed_timer_moves_it_on", func() {}, map[model.TaskID]bool{id: true}, true},
		{"MG-16_a_slot_wait_moves_it_on", func() { s.slotWaits[id] = &slotWait{} }, nil, true},
		{"MG-16_a_held_merge_moves_it_on", func() { s.held[id] = mergeJob{} }, nil, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clear(s.busy)
			clear(s.held)
			clear(s.slotWaits)
			tc.setup()
			if got := s.waitsOnSomething(t.Context(), id, tc.armed); got != tc.want {
				t.Errorf("waitsOnSomething = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("MG-14_a_fix_task_with_no_held_merge_restarts_nothing", func(t *testing.T) {
		if err := s.retryFixHeld(t.Context(), id); err != nil {
			t.Errorf("retryFixHeld = %v, want nil", err)
		}
	})
	t.Run("MG-16_a_task_without_a_verdict_has_none", func(t *testing.T) {
		if _, ok, err := s.latestVerdict(t.Context(), id); ok || err != nil {
			t.Errorf("latestVerdict = %v, %v; want none", ok, err)
		}
	})
}

// see SCENARIOS MG-16
func TestGatedUnreadableStore(t *testing.T) {
	t.Run("MG-16_an_unreadable_store_is_an_error_never_a_verdict", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := &Scheduler{d: Deps{Store: h.st}, busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{},
			slotWaits: map[model.TaskID]*slotWait{}}
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		p := config.Project{Name: projAlpha}
		s.d.Owner = h.withOwner()
		if err := s.askGated(t.Context(), p, "a1", "text"); err == nil {
			t.Error("askGated on a closed store = nil, want an error")
		}
		if err := s.closeGated(t.Context(), "a1"); err == nil {
			t.Error("closeGated on a closed store = nil, want an error")
		}
		if err := s.watchGated(t.Context(), p); err == nil {
			t.Error("watchGated on a closed store = nil, want an error")
		}
		if _, _, err := s.latestVerdict(t.Context(), "a1"); err == nil {
			t.Error("latestVerdict on a closed store = nil, want an error")
		}
		if !s.waitsOnSomething(t.Context(), "a1", nil) {
			t.Error("waitsOnSomething with an unreadable lease = false, want true: fail closed")
		}
	})
}

// see SCENARIOS QL-16
func TestOwnerPathsNeedGo(t *testing.T) {
	const list, guardCode = ".fanin/owner-paths", "internal/gate/gate.go"
	ownerRig := func(t *testing.T, files ...string) *mergeRig {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = files
		r.f.contents = map[string]string{list: "internal/gate/\n"}
		r.gates = &fakeGates{forge: r.f, ownerList: list}
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		return r
	}
	t.Run("QL-16_a_pr_on_a_guard_path_is_ready_for_go_and_the_go_merges", func(t *testing.T) {
		r := ownerRig(t, guardCode)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if v := r.greenVerdictOf("a1"); !v.Ready || !strings.Contains(v.Summary, guardCode) {
			t.Errorf("verdict = %+v, want ready and naming %s", v, guardCode)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want gating until the go", got)
		}
		r.goMerge("a1")
		r.until(r.taskIn("a1", model.TaskDone))
	})
	t.Run("QL-16_editing_the_list_needs_the_go", func(t *testing.T) {
		r := ownerRig(t, list)
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if q := r.gatedQuestions()[0]; !strings.Contains(q.Question, list) {
			t.Errorf("question = %q, want it naming %s", q.Question, list)
		}
	})
	t.Run("QL-16_a_pr_outside_merges_without_a_go", func(t *testing.T) {
		r := ownerRig(t, "cmd/fanin/main.go")
		r.until(r.taskIn("a1", model.TaskDone))
		if n := len(r.gatedQuestions()); n != 0 {
			t.Errorf("open questions = %d, want none", n)
		}
	})
}

// see SCENARIOS GH-51
func TestUnparsedVerdictRegates(t *testing.T) {
	t.Run("GH-51_a_gating_task_with_an_unparsed_verdict_reads_the_gate_again", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.withOwner()
		f := &fakeForge{prs: []forge.PR{pendingPR()}}
		h.gates = &fakeGates{forge: f}
		h.seedOpenPR("a1", model.TaskGating)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
				Detail: `{"gate":"github","state":"red","ready":false,"pr":42,"summary":"RED: advisory, not wa`})
			return err
		})
		h.start()
		h.until(func() bool { return f.prReads() >= 1 })
	})
}

// see SCENARIOS MG-16
func TestGreenVerdictOfOldHead(t *testing.T) {
	t.Run("MG-16_a_gate_running_on_a_newer_head_is_not_a_stale_green_verdict_stuck", func(t *testing.T) {
		cfg := testConfig()
		cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
		h := newHarness(t, cfg)
		h.seedOpenPR("a1", model.TaskGating)
		h.tx(func(ctx context.Context, tx *store.Tx) error {
			v := model.GateVerdict{State: model.VerdictGreen, PR: heldPR, Head: "headA", Summary: "GREEN", At: h.clk.Now()}
			detail, err := v.Detail()
			if err != nil {
				return err
			}
			_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
				Detail: detail})
			return err
		})
		s := &Scheduler{d: Deps{Store: h.st, Clock: h.clk, Owner: h.withOwner(), Log: slog.New(slog.DiscardHandler)},
			busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{}, slotWaits: map[model.TaskID]*slotWait{},
			gates: map[model.TaskID]gate.State{}, heads: newHeadState()}
		// The head moved to B and its gate is waiting on pending checks.
		s.heads.gated["a1"] = "headB"
		s.gates["a1"] = gate.State{Waits: 1}
		h.clk.Advance(2 * stallLimit)
		p := cfg.Projects[0]
		if err := s.watchGated(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if _, waits := s.gates["a1"]; !waits {
			t.Fatal("gate wait of head B is gone, want it recorded")
		}
		if n := len(h.gatedQuestions()); n != 0 {
			t.Errorf("gated questions = %d, want none while head B's gate runs", n)
		}
		// Without a gate wait the stale green verdict of head A is still a stuck task only on head A.
		delete(s.gates, "a1")
		s.heads.gated["a1"] = "headA"
		if err := s.watchGated(t.Context(), p); err != nil {
			t.Fatal(err)
		}
		if n := len(h.gatedQuestions()); n != 1 {
			t.Errorf("gated questions = %d, want one for the stuck green head A", n)
		}
	})
}
