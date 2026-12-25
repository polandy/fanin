package sched

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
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

// mergesOther reports the green PR mergesPR for the first run of id and waits until it merged.
func (r *mergeRig) mergesOther(id model.TaskID) {
	r.t.Helper()
	other := headed(greenPR(), "other1")
	other.Number, other.HeadBranch = mergesPR, pushOther
	r.f.answerFor(other)
	r.report(r.run(RunID(id, 1)), model.Result{Kind: model.ResultDonePR, PR: mergesPR})
	r.until(r.taskIn(id, model.TaskDone))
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
	parallel(t)
	t.Run("CF-7_another_merge_that_makes_the_waiting_PR_conflict_closes_its_question_and_nudges_once", func(t *testing.T) {
		r, run := waitingRig(t, nil, "a2")
		r.guarded(false)
		r.f.answerFor(conflictPR())
		r.mergesOther("a2")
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

	t.Run("CF-7_without_a_free_slot_the_question_closes_at_once_and_the_nudge_follows_also_after_a_restart", func(t *testing.T) {
		r, run := waitingRig(t, func(r *mergeRig) { r.cfg.Projects[0].MaxParallel, r.cfg.Projects[0].MaxActivePRs = 1, 4 })
		r.guarded(false)
		r.addTask(ownerTask("a2"))
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		r.f.answer(conflictPR())
		r.advance(ReconcileEvery)
		r.noBackground()
		if qs := r.gatedQuestions(); len(qs) != 0 {
			t.Errorf("gated questions while the nudge waits for a slot = %+v, want none", qs)
		}
		if v := r.lastVerdict("a1"); v.Ready || v.Reason != model.ReasonConflict {
			t.Errorf("verdict = %+v, want out of ready for go for the conflict", v)
		}
		if err := r.owner().Go(t.Context(), "a1"); !errors.Is(err, owner.ErrNotReady) || !strings.Contains(err.Error(), "conflicts with its base") {
			t.Errorf("Go = %v, want ErrNotReady naming the conflict", err)
		}
		r.stop()
		r.reopen()
		r.withOwner()
		r.start()
		r.noBackground()
		if n := r.events("a1", model.EventWorkerNudged); len(n) != 0 {
			t.Errorf("nudges without a slot = %q, want none", n)
		}
		r.mergesOther("a2")
		r.advance(SlotRepoll)
		r.conflictNudged(run)
	})

	t.Run("CF-7_a_stop_right_after_the_conflict_is_stored_still_brings_the_nudge_after_the_restart", func(t *testing.T) {
		var stored atomic.Bool
		f := newFaultState(func(_ int, op string) error {
			if stored.Load() {
				return storetest.ErrCrash
			}
			stored.Store(strings.Contains(op, string(model.EventGateVerdict)))
			return nil
		})
		r, run := waitingRig(t, func(r *mergeRig) {
			r.faults, r.storeOpts = f, []store.Option{store.WithWriteHook(f.hook)}
			r.reopen()
			r.withOwner()
		})
		r.f.answer(conflictPR())
		f.arm()
		if !r.guard(func() {
			r.advance(ReconcileEvery)
			r.until(f.crashedNow)
			r.quiet()
		}, func(*fakeRuntime) { r.withOwner() }) {
			t.Fatalf("no crash after the conflict verdict in %v", f.writes())
		}
		r.conflictNudged(run)
		r.noMerge()
	})

	t.Run("CF-7_a_conflict_whose_write_fails_keeps_the_question_and_the_next_read_nudges", func(t *testing.T) {
		var fail atomic.Bool
		r, run := waitingRig(t, func(r *mergeRig) {
			r.storeOpts = []store.Option{store.WithWriteHook(func(_ int, op string) error {
				if strings.Contains(op, string(model.EventGateVerdict)) && fail.CompareAndSwap(true, false) {
					return errInjectedWrite
				}
				return nil
			})}
			r.reopen()
			r.withOwner()
		})
		r.onLoop(func(ctx context.Context) {
			asked := r.s.askedHead["a1"]
			fail.Store(true)
			if err := r.s.conflictFound(ctx, r.alpha(), r.run(run.ID), prNumber, conflictPR()); !errors.Is(err, errInjectedWrite) {
				t.Errorf("conflictFound = %v, want the failed write", err)
			}
			_, waits := r.s.gates["a1"]
			if got := r.s.askedHead["a1"]; asked == "" || got != asked || waits {
				t.Errorf("asked head = %q, gate wait = %t; want %q still asked and no wait", got, waits, asked)
			}
		})
		if n := len(r.gatedQuestions()); n != 1 {
			t.Errorf("gated questions = %d, want the one kept", n)
		}
		r.f.answer(conflictPR())
		r.advance(ReconcileEvery)
		r.conflictNudged(run)
	})

	t.Run("CF-7_a_go_given_at_the_same_moment_is_refused_with_the_reason_and_merges_nothing", func(t *testing.T) {
		r, run := waitingRig(t, nil)
		r.f.answer(conflictPR())
		// The go is in the store and the loop meets the conflict before it reads the go.
		r.onLoop(func(ctx context.Context) {
			if _, err := r.owner().Answer(ctx, "a1", "1", owner.Ref{}); err != nil {
				t.Errorf("Answer = %v, want the go taken", err)
			}
			if err := r.s.conflictFound(ctx, r.alpha(), r.run(run.ID), prNumber, conflictPR()); err != nil {
				t.Errorf("conflictFound = %v, want nil", err)
			}
		})
		r.conflictNudged(run)
		r.until(r.hasEvent("a1", model.EventGoEnded))
		want := []string{"go for " + greenPR().HeadSHA + " ended: the PR conflicts with its base"}
		if diff := cmp.Diff(want, r.events("a1", model.EventGoEnded)); diff != "" {
			t.Errorf("go_ended (-want +got):\n%s", diff)
		}
		r.noMerge()
	})
}

// TestGoOvertaken: of the reds that share the reason conflict only a conflict with the base ends a go (see SCENARIOS
// CF-7, EA-3).
func TestGoOvertaken(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		cause gate.Cause
		want  bool
	}{
		{gate.CauseConflict, true}, {gate.CauseSeries, false}, {gate.CauseReserve, false}, {gate.CauseClash, false},
	} {
		t.Run("CF-7_a_red_for_"+string(tc.cause), func(t *testing.T) {
			r, run := waitingRig(t, nil)
			r.onLoop(func(ctx context.Context) {
				if err := r.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
					_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerGo, Project: projAlpha, TaskID: "a1"})
					return err
				}); err != nil {
					t.Error(err)
					return
				}
				res := gate.Result{Verdict: gate.Red, Cause: tc.cause, Head: greenPR().HeadSHA}
				v := model.GateVerdict{PR: prNumber, Head: greenPR().HeadSHA}
				if err := r.s.redVerdict(ctx, r.alpha(), run, v, res); err != nil {
					t.Error(err)
					return
				}
				if got, err := r.s.goOvertaken(ctx, "a1"); err != nil || got != tc.want {
					t.Errorf("goOvertaken = %t, %v; want %t", got, err, tc.want)
				}
			})
		})
	}
}
