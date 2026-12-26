package sched

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// ownerGoDetail is the detail of an owner_go event.
const ownerGoDetail = "owner go: merge"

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
		r.endedEarly("it was given before the head was ready for the go, so it covers no owner finding")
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
	t.Run("MG-51_a_head_without_checks_waits_for_a_go_on_its_ready_verdict", func(t *testing.T) {
		r := giteaPushRig(t, newGiteaOpener(t, http.StatusOK, nil, []string{firstCommit}))
		r.cfg.Projects[0].Gate.Gitea = config.GiteaGate{PollInterval: config.Duration(time.Minute), NociAfterPolls: 2, MaxPolls: 4}
		r.m.greenHeads = func(int) []string { return []string{headSecond} }
		r.f.answer(headed(noChecksPR(), headSecond))
		r.start()
		r.report(r.startPR("a1", ""), model.Result{Kind: model.ResultPushed, Branch: headBranch})
		r.until(func() bool { _, ok := r.timers("a1")[gate.TimerPoll]; return ok })
		r.goFor(headSecond)
		r.quiet()
		r.noBackground()
		r.noMerge()
		for range 2 {
			r.advance(time.Minute)
			r.noBackground()
		}
		r.until(func() bool { return r.lastVerdict("a1").Ready })
		r.quiet()
		r.noBackground()
		r.noMerge()
		r.goFor(headSecond)
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{headSecond}, r.m.boundHeads()); diff != "" {
			t.Errorf("bound heads (-want +got):\n%s", diff)
		}
	})
}

// redAfterGo gives the early go for a1 and has the review turn its head red after it.
func (r *mergeRig) redAfterGo() {
	r.t.Helper()
	r.approveGo()
	r.quiet()
	r.noBackground()
	verdicts := len(r.events("a1", model.EventGateVerdict))
	r.f.answer(reviewRedPR())
	r.readAgain()
	r.verdicts(verdicts + 1)
	r.noBackground()
	r.onLoop(func(context.Context) {
		if !r.s.standingGo("a1", greenPR().HeadSHA) {
			r.t.Fatal("the early go does not stand after the red, want it judged on the next green")
		}
	})
}

// laterVerdict is the go_ended reason of an early go that a verdict followed.
const laterVerdict = "it was given before the head was ready for the go, and the gate gave a verdict since"

// endedEarly checks that the early go ended once because of why and was carried nowhere.
func (r *mergeRig) endedEarly(why string) {
	r.t.Helper()
	want := []string{"go for " + greenPR().HeadSHA + " ended: " + why}
	if diff := cmp.Diff(want, r.events("a1", model.EventGoEnded)); diff != "" {
		r.t.Errorf("go_ended (-want +got):\n%s", diff)
	}
	if got := r.events("a1", model.EventGoCarried); len(got) != 0 {
		r.t.Errorf("go_carried = %q, want none", got)
	}
}

// greenMerge has fanind merge the base into a1's head, reads the merge green and checks that it only waits for the go.
func (r *mergeRig) greenMerge() {
	r.t.Helper()
	bw := &pureBranches{parents: map[string]string{goM1: greenPR().HeadSHA}}
	r.onLoop(func(context.Context) {
		r.s.d.Branches = bw
		r.s.madeMerge("a1", goM1)
	})
	r.f.answer(headed(greenPR(), goM1))
	r.advance(time.Minute)
	r.until(func() bool { v := r.lastVerdict("a1"); return v.Ready && v.Head == goM1 })
	r.noBackground()
	r.noMerge()
}

// see SCENARIOS MG-52
func TestEarlyGoEndsWithTheNextVerdict(t *testing.T) {
	parallel(t)
	t.Run("MG-52_a_red_on_the_same_head_after_the_early_go_ends_it_and_the_green_asks", func(t *testing.T) {
		r := earlyGoRig(t, false)
		r.redAfterGo()
		r.f.answer(greenPR())
		r.advance(time.Minute)
		r.until(func() bool { return r.lastVerdict("a1").Ready })
		r.noBackground()
		r.noMerge()
		r.endedEarly(laterVerdict)
		r.approveGo()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges after the go on the ready verdict (-want +got):\n%s", diff)
		}
	})
	t.Run("MG-52_an_early_go_is_not_carried_over_a_base_merge_after_a_red", func(t *testing.T) {
		r := earlyGoRig(t, false)
		r.redAfterGo()
		r.greenMerge()
		r.endedEarly(laterVerdict)
	})
	t.Run("MG-52_an_early_go_is_not_carried_over_a_base_merge_without_a_verdict_since", func(t *testing.T) {
		r := earlyGoRig(t, false)
		verdicts := len(r.events("a1", model.EventGateVerdict))
		r.approveGo()
		r.quiet()
		r.noBackground()
		if n := len(r.events("a1", model.EventGateVerdict)); n != verdicts {
			t.Fatalf("gate verdicts = %d, want still %d: none since the go", n, verdicts)
		}
		r.greenMerge()
		r.endedEarly("it was given before the head was ready for the go, so it is not carried to another head")
		r.approveGo()
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges after the go on the ready verdict (-want +got):\n%s", diff)
		}
	})
}

// goFor records the owner's go for a1 bound to head.
func (r *mergeRig) goFor(head string) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error { return addGo(ctx, tx, head) })
}

func addGo(ctx context.Context, tx *store.Tx, head string) error {
	ev := model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: "a1", Detail: ownerGoDetail}
	if head != "" {
		ev.Attrs = model.Attrs{model.AttrHead: head}
	}
	_, err := tx.AppendEvent(ctx, ev)
	return err
}

// see SCENARIOS MG-51
func TestGoCovers(t *testing.T) {
	red := model.GateVerdict{State: model.VerdictRed, PR: prNumber, Head: headFirst, Reason: model.ReasonCIRed}
	ready := model.GateVerdict{State: model.VerdictGreen, Ready: true, PR: prNumber, Head: headFirst}
	for _, tc := range []struct {
		name  string
		steps []any
		want  bool
	}{
		{"no_go", []any{ready}, false},
		{"a_go_before_any_verdict", []any{headFirst, ready}, false},
		{"a_go_on_a_red_verdict", []any{ready, red, headFirst, ready}, false},
		{"a_go_on_the_ready_verdict", []any{ready, headFirst, red}, true},
		{"a_go_for_another_head", []any{ready, headSecond}, false},
		{"a_go_without_a_head_on_the_ready_verdict", []any{ready, ""}, true},
		{"the_newest_go_counts", []any{headFirst, ready, headFirst}, true},
		{"a_go_after_the_task_left_gating", []any{ready, model.TaskRunning, model.TaskGating, headFirst}, false},
		{"a_go_on_a_ready_verdict_since_the_task_came_back", []any{ready, model.TaskRunning, model.TaskGating, ready, headFirst}, true},
	} {
		t.Run("MG-51_"+tc.name, func(t *testing.T) {
			st := carryStore(t, clock.NewManual(epoch))
			for _, step := range append([]any{model.TaskRunning, model.TaskGating}, tc.steps...) {
				if err := st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
					if to, ok := step.(model.TaskState); ok {
						return tx.SetTaskState(ctx, "a1", to, "")
					}
					v, ok := step.(model.GateVerdict)
					if !ok {
						return addGo(ctx, tx, step.(string))
					}
					detail, attrs, err := v.Record()
					if err != nil {
						return err
					}
					_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: projAlpha, TaskID: "a1",
						Detail: detail, Attrs: attrs})
					return err
				}); err != nil {
					t.Fatal(err)
				}
			}
			g, _ := newUnitGate(t, Deps{Store: st})
			if got, err := g.goCovers(t.Context(), "a1"); err != nil || got != tc.want {
				t.Errorf("goCovers = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	t.Run("MG-51_an_unreadable_store_is_an_error_of_the_re-gate_and_never_a_covered_go", func(t *testing.T) {
		g, _ := newUnitGate(t, Deps{Store: closedStore(t, clock.NewManual(epoch)), Gates: &fakeGates{forge: &fakeForge{}}})
		_, _, err := g.readGate(t.Context(), mergeJob{p: config.Project{Name: projAlpha}, pr: prNumber, goHead: headFirst,
			run: model.Run{TaskID: "a1"}, shape: model.ShapePR})
		if err == nil || !strings.Contains(err.Error(), "what the go of a1 covers") {
			t.Errorf("readGate = %v, want the unread go", err)
		}
	})
	t.Run("MG-51_an_unreadable_store_ends_no_go", func(t *testing.T) {
		g, _ := newUnitGate(t, Deps{Store: closedStore(t, clock.NewManual(epoch))})
		g.host = standingHost{gateHost: g.host}
		res := gate.Result{Verdict: gate.Red, Cause: gate.CauseOwner, Head: headFirst, Reasons: []string{"loosens"}}
		run := model.Run{ID: "r1", TaskID: "a1"}
		for name, err := range map[string]error{
			"awaitGo":      g.awaitGo(t.Context(), config.Project{Name: projAlpha}, run, model.GateVerdict{}, res, model.StopGuard, "why"),
			"mergeOrReady": g.mergeOrReady(t.Context(), config.Project{Name: projAlpha}, run, model.GateVerdict{}, res, false, "why"),
		} {
			if err == nil {
				t.Errorf("%s = nil, want the read error", name)
			}
		}
	})
}

// see SCENARIOS MG-52
func TestAnUnreadableGoIsNotCarried(t *testing.T) {
	parallel(t)
	t.Run("MG-52_an_unreadable_store_neither_carries_nor_ends_the_go", func(t *testing.T) {
		g := newGoRig(t).asked()
		run := g.run(RunID("a1", 1))
		g.onLoop(func(ctx context.Context) {
			dead, cancel := context.WithCancel(ctx)
			cancel()
			g.s.goHead["a1"] = goH0
			err := g.s.settleGo(dead, g.alpha(), run, gate.Result{Head: goM1}, func(context.Context) error {
				t.Error("the step after the unread go ran")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), "whether the go of a1 still holds") {
				t.Errorf("settleGo = %v, want the unread go", err)
			}
			if g.s.goHead["a1"] != goH0 {
				t.Errorf("go head = %q, want it unchanged", g.s.goHead["a1"])
			}
			delete(g.s.goHead, "a1")
		})
	})
}

// standingHost is a gate host whose go stands for every head.
type standingHost struct{ gateHost }

func (standingHost) standingGo(model.TaskID, string) bool    { return true }
func (standingHost) slotWaiting() map[model.TaskID]*slotWait { return nil }
