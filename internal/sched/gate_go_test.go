package sched

import (
	"context"
	"errors"
	"fmt"
	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/owner"
	"log/slog"
	"slices"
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
func (h *harness) greenVerdictOf(id model.TaskID) model.GateVerdict {
	h.t.Helper()
	v, ok := h.lastVerdict(id)
	if !ok {
		h.t.Fatalf("task %s has no gate verdict", id)
	}
	return v
}

// lastVerdict is the newest gate verdict of task id; ok is false when it has none.
func (h *harness) lastVerdict(id model.TaskID) (model.GateVerdict, bool) {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type != model.EventGateVerdict {
			continue
		}
		v, err := model.GateVerdictOf(evs[i])
		if err != nil {
			h.t.Fatal(err)
		}
		return v, true
	}
	return model.GateVerdict{}, false
}

// see SCENARIOS MG-14
func TestCIHoldRepoint(t *testing.T) {
	parallel(t)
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
	parallel(t)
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
		if v.Reason != model.ReasonGuardedPath {
			t.Errorf("verdict reason = %q, want %q: the confirm session is asked for on it (OA-107)", v.Reason, model.ReasonGuardedPath)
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
		if !strings.Contains(q.Options[0].Description, "confirm session") {
			t.Errorf("Go option = %q, want it to name the confirm session (OA-107)", q.Options[0].Description)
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
	parallel(t)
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

// stuckRig is a started gating task a1 whose green verdict for greenPR's head neither merges nor waits; the forge
// answers now.
func stuckRig(t *testing.T, now forge.PR) *harness {
	t.Helper()
	return stuckRigWith(t, &fakeGates{forge: &fakeForge{prs: []forge.PR{now}}})
}

// stuckRigWith is stuckRig whose gates are gates; nil has no gate reader.
func stuckRigWith(t *testing.T, gates *fakeGates) *harness {
	t.Helper()
	cfg := testConfig()
	cfg.Projects[0].LoopStallAfter = config.Duration(stallLimit)
	h := newHarness(t, cfg)
	if gates != nil {
		h.gates = gates
	}
	h.withOwner()
	h.seedOpenPR("a1", model.TaskGating)
	h.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetLoopState(ctx, store.LoopState{TaskID: "a1", GatedHead: greenPR().HeadSHA}); err != nil {
			return err
		}
		v := model.GateVerdict{Gate: string(forge.KindGitHub), State: model.VerdictGreen, PR: heldPR,
			Repo: repoAlpha, Head: greenPR().HeadSHA, Summary: "GREEN", At: h.clk.Now()}
		detail, attrs, err := v.Record()
		if err != nil {
			return err
		}
		_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
			Detail: detail, Attrs: attrs})
		return err
	})
	h.start()
	return h
}

// see SCENARIOS MG-16
func TestGreenGatingStuck(t *testing.T) {
	parallel(t)
	t.Run("MG-16_a_gating_task_with_a_green_verdict_that_neither_merges_nor_waits_is_raised", func(t *testing.T) {
		h := stuckRig(t, greenPR())
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.gatedQuestions()) == 1 })
		q := h.gatedQuestions()[0]
		if q.TaskID != "a1" || !strings.Contains(q.Question, "#") || !strings.Contains(q.Question, "green") {
			t.Errorf("question = %+v, want one for a1 naming its green PR", q)
		}
		if q.Head != greenPR().HeadSHA {
			t.Errorf("question head = %q, want the green head %s its Go binds to", q.Head, greenPR().HeadSHA)
		}
		h.advance(2 * stallLimit)
		if n := len(h.gatedQuestions()); n != 1 {
			t.Errorf("stuck questions after more waiting = %d, want still one", n)
		}
	})
	t.Run("MG-16_a_head_moved_to_pending_checks_since_the_green_read_asks_nothing_and_gates_again", func(t *testing.T) {
		moved := pendingPR()
		moved.HeadSHA = movedHead
		h := stuckRig(t, moved)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return h.gatePhaseAt("a1", movedHead) })
		if v, _ := h.lastVerdict("a1"); v.Head == movedHead && v.State == model.VerdictGreen {
			t.Errorf("verdict of the moved head = %+v, want not green while its checks are pending", v)
		}
		if n := len(h.gatedQuestions()); n != 0 {
			t.Errorf("gated questions = %d, want none: the green verdict was for an older head", n)
		}
	})
	t.Run("MG-16_without_a_gate_reader_it_asks_from_the_verdict", func(t *testing.T) {
		h := stuckRigWith(t, nil)
		h.clk.Advance(stallLimit)
		h.until(func() bool { return len(h.gatedQuestions()) == 1 })
		if q := h.gatedQuestions()[0]; q.Head != greenPR().HeadSHA {
			t.Errorf("question head = %q, want the verdict's head %s", q.Head, greenPR().HeadSHA)
		}
	})
	t.Run("MG-16_a_green_verdict_inside_the_limit_asks_nothing", func(t *testing.T) {
		h := stuckRig(t, greenPR())
		h.advance(stallLimit - time.Minute)
		if n := len(h.gatedQuestions()); n != 0 {
			t.Errorf("stuck questions = %d, want none inside loop_stall_after", n)
		}
	})
}

// gatePhaseAt reports whether task id has a gate_phase event for PR head head.
func (h *harness) gatePhaseAt(id model.TaskID, head string) bool {
	h.t.Helper()
	evs, err := h.st.Events(h.t.Context(), id)
	if err != nil {
		h.t.Fatal(err)
	}
	return slices.ContainsFunc(evs, func(ev model.Event) bool {
		return ev.Type == model.EventGatePhase && ev.Attrs[model.AttrHead] == head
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
	s := wired(&Scheduler{d: Deps{Store: h.st}, busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{},
		slotWaits: map[model.TaskID]*slotWait{}})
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
	parallel(t)
	t.Run("MG-16_an_unreadable_store_is_an_error_never_a_verdict", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		s := wired(&Scheduler{d: Deps{Store: h.st}, busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{},
			slotWaits: map[model.TaskID]*slotWait{}})
		if err := h.st.Close(); err != nil {
			t.Fatal(err)
		}
		p := config.Project{Name: projAlpha}
		s.d.Owner = h.withOwner()
		if err := s.askGated(t.Context(), p, "a1", model.StopOther, goCover{}, "text"); err == nil {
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

// see SCENARIOS QL-16, QL-60, QL-61
func TestOwnerPathsNeedGo(t *testing.T) {
	parallel(t)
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

	protectedPathsNeedGo(t)
}

// protectedPathsNeedGo runs the cases of the paths protected in every project (SCENARIOS QL-60, QL-61).
func protectedPathsNeedGo(t *testing.T) {
	t.Helper()
	// The task has no allowed_paths and the project neither guard_paths nor an owner-path list.
	rig := func(t *testing.T, file, patch string) *mergeRig {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = []string{file}
		r.f.patches = []forge.FilePatch{{Path: file, Patch: patch}}
		r.gates = &fakeGates{forge: r.f}
		r.start()
		r.report(r.startPR("a1", ""), donePR)
		return r
	}
	for _, file := range []string{workflowFile, guardedMakefile} {
		t.Run("QL-60_a_pr_without_any_project_setting_waits_for_the_go_"+file, func(t *testing.T) {
			r := rig(t, file, looseningPatch)
			r.until(func() bool { return len(r.gatedQuestions()) == 1 })
			if q := r.gatedQuestions()[0]; !strings.Contains(q.Question, file) {
				t.Errorf("question = %q, want it naming %s", q.Question, file)
			}
			r.goMerge("a1")
			r.until(r.taskIn("a1", model.TaskDone))
		})
	}
	t.Run("QL-61_a_neutral_change_of_the_makefile_merges_without_a_go", func(t *testing.T) {
		r := rig(t, guardedMakefile, "@@ -1 +1 @@\n-# a\n+# b\n")
		r.until(r.taskIn("a1", model.TaskDone))
		if n := len(r.events("a1", model.EventQuestionAsked)); n != 0 {
			t.Errorf("questions = %d, want none", n)
		}
	})
	t.Run("QL-60_a_go_for_an_older_head_does_not_pass_a_newer_one", func(t *testing.T) {
		g := newGoRig(t)
		g.gates = &fakeGates{forge: g.f}
		g.f.files = []string{workflowFile}
		g.f.patches = []forge.FilePatch{{Path: workflowFile, Patch: looseningPatch}}
		g.bw.errs[goM1] = fmt.Errorf("%w: a worker commit", ErrNotPure)
		g.asked()
		g.base.moves(goH0)
		g.answerGo()
		g.asksAgainFor(goM1, "a worker commit")
	})
}

// see SCENARIOS GH-51
func TestUnparsedVerdictRegates(t *testing.T) {
	parallel(t)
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
	parallel(t)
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
		s := wired(&Scheduler{d: Deps{Store: h.st, Clock: h.clk, Owner: h.withOwner(), Log: slog.New(slog.DiscardHandler)},
			busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{}, slotWaits: map[model.TaskID]*slotWait{},
			gates: map[model.TaskID]gate.State{}, heads: newHeadState()})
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

// see SCENARIOS MG-16
func TestStuckRead(t *testing.T) {
	parallel(t)
	unread := errors.New("forge down")
	tests := []struct {
		name    string
		res     gate.Result
		err     error
		older   bool
		asks    bool
		regates bool
	}{
		{"MG-16_pending_checks_on_a_moved_head_ask_nothing_and_gate_again",
			gate.Result{Verdict: gate.Pending, Head: movedHead}, nil, false, false, true},
		{"MG-16_a_green_moved_head_asks_nothing_and_gates_again",
			gate.Result{Verdict: gate.Green, Head: movedHead}, nil, false, false, true},
		{"MG-16_an_unreadable_gate_asks_nothing_and_gates_again", gate.Result{}, unread, false, false, true},
		{"MG-16_green_on_the_verdict_head_asks_bound_to_it",
			gate.Result{Verdict: gate.Green, Head: greenPR().HeadSHA}, nil, false, true, false},
		{"MG-16_a_newer_verdict_since_the_read_asks_nothing",
			gate.Result{Verdict: gate.Green, Head: greenPR().HeadSHA}, nil, true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := stuckRig(t, greenPR())
			h.noBackground()
			v := h.greenVerdictOf("a1")
			if tt.older {
				v.At = v.At.Add(-time.Minute)
			}
			run := h.run(RunID("a1", 1))
			var err error
			var regated bool
			h.onLoop(func(ctx context.Context) {
				err = h.s.stuckRead(ctx, h.alpha(), run, heldPR, v, tt.res, tt.err)
				regated = h.s.busy["a1"] != turnIdle
			})
			if err != nil {
				t.Fatal(err)
			}
			if regated != tt.regates {
				t.Errorf("gate turn started = %v, want %v", regated, tt.regates)
			}
			qs := h.gatedQuestions()
			if got := len(qs) == 1; got != tt.asks {
				t.Fatalf("gated questions = %+v, want asked %v", qs, tt.asks)
			}
			if tt.asks && qs[0].Head != greenPR().HeadSHA {
				t.Errorf("question head = %q, want %s", qs[0].Head, greenPR().HeadSHA)
			}
		})
	}
}

// see SCENARIOS MG-34
func TestOwnerGoHead(t *testing.T) {
	parallel(t)
	t.Run("MG-34_a_go_for_an_older_head_is_refused_and_binds_nothing", func(t *testing.T) {
		h := stuckRig(t, greenPR())
		h.noBackground()
		var err error
		var bound string
		h.onLoop(func(ctx context.Context) {
			h.s.heads.gated["a1"] = movedHead
			err = h.s.ownerGo(ctx, h.alpha(), "a1", greenPR().HeadSHA)
			bound = h.s.goHead["a1"]
		})
		if err != nil {
			t.Fatal(err)
		}
		if bound != "" {
			t.Errorf("go head = %q, want none: the go was for an older head", bound)
		}
		if n := len(h.events("a1", model.EventMerged)); n != 0 {
			t.Errorf("merged events = %d, want none", n)
		}
	})
}

// see SCENARIOS MG-34, OA-107
func TestGatedGoMerges(t *testing.T) {
	parallel(t)
	merges := []string{merged42, hooked42}
	t.Run("OA-107_the_Go_answer_on_an_owner_path_is_refused_and_the_session_go_merges_that_head", func(t *testing.T) {
		r := prRig(t, mergeConfig())
		r.withOwner()
		r.f.files = []string{guardedMakefile}
		r.f.patches = []forge.FilePatch{{Path: guardedMakefile, Patch: looseningPatch}}
		r.gates = &fakeGates{forge: r.f, guard: []string{guardedMakefile}}
		r.start()
		r.readyPR()
		r.until(func() bool { return len(r.gatedQuestions()) == 1 })
		if q := r.gatedQuestions()[0]; q.Head != greenPR().HeadSHA {
			t.Fatalf("question head = %q, want the ready head %s", q.Head, greenPR().HeadSHA)
		}
		if _, err := r.owner().Answer(t.Context(), "a1", "1", owner.Ref{}); !errors.Is(err, owner.ErrConfirmSession) {
			t.Fatalf("Answer Go = %v, want ErrConfirmSession", err)
		}
		if n := len(r.gatedQuestions()); n != 1 || len(r.log.all()) != 0 {
			t.Fatalf("after the refusal: %d questions, merges %v; want the question open and no merge", n, r.log.all())
		}
		if err := r.sessionGo(t.Context(), "a1"); err != nil {
			t.Fatal(err)
		}
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-34_SP-18_a_go_for_a_head_given_while_fanind_is_down_merges_that_head_after_the_start", func(t *testing.T) {
		r := policyRig(t, config.MergePolicyGo, nil, forge.KindGitHub, codeFile)
		r.start()
		r.readyPR()
		r.quiet()
		r.stop()
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: "a1",
				Detail: ownerGoDetail, Attrs: model.Attrs{model.AttrHead: greenPR().HeadSHA}})
			return err
		})
		r.restartWith(func(*fakeRuntime) {})
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff(merges, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS MG-16
func TestStuckReadNotGating(t *testing.T) {
	parallel(t)
	t.Run("MG-16_a_read_that_returns_after_the_task_left_gating_asks_nothing", func(t *testing.T) {
		h := newHarness(t, mergeConfig())
		if err := h.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "x", Shape: model.ShapePR})
		}); err != nil {
			t.Fatal(err)
		}
		s := wired(&Scheduler{d: Deps{Store: h.st}, busy: map[model.TaskID]turnState{}, held: map[model.TaskID]mergeJob{},
			slotWaits: map[model.TaskID]*slotWait{}, stuckReads: map[model.TaskID]bool{}})
		err := s.stuckRead(t.Context(), h.cfg.Projects[0], model.Run{ID: "r1", TaskID: "a1"}, prNumber,
			model.GateVerdict{State: model.VerdictGreen}, gate.Result{}, nil)
		if err != nil || len(h.gatedQuestions()) != 0 {
			t.Errorf("stuckRead = %v with %d questions, want nil and none for a queued task", err, len(h.gatedQuestions()))
		}
	})
}
