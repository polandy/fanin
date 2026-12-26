package sched

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// carriedGate is a carriedRig whose task gates on head2, whose files are inside the scope, while the fresh run works on;
// files are those of any other head.
func carriedGate(t *testing.T, files []string, opts ...func(*mergeRig)) (*mergeRig, *fakeScopes, model.Run) {
	t.Helper()
	open := newStepHold()
	close(open.entered)
	var sc *fakeScopes
	r, run := carriedRig(t, files, true, headSecond, nil, append(opts, func(r *mergeRig) {
		sc = r.scopes.(*fakeScopes)
		r.scopes = heldScopes{fakeScopes: sc, hold: open}
	})...)
	r.f.answer(headed(pendingPR(), headSecond))
	r.headSeen(projAlpha, headBranch)
	r.until(r.taskIn("a1", model.TaskGating))
	r.drained()
	if got := r.run(run.ID).State; got != model.RunWorking {
		t.Fatalf("fresh run = %s, want %s", got, model.RunWorking)
	}
	return r, sc, run
}

// scopedOn reports whether fanin/scope was posted on sha.
func (f *fakeScopes) scopedOn(sha string) bool {
	return slices.ContainsFunc(f.posted(), func(c scopeCall) bool { return c.Head == sha })
}

// see SCENARIOS GH-105
func TestHeadPushedOnACarriedGate(t *testing.T) {
	parallel(t)
	passes := func(r *mergeRig) {
		for range 3 {
			r.drained()
			r.advance(ReconcileEvery)
		}
		r.drained()
	}
	gate := func(r *mergeRig, run model.Run) {
		r.onLoop(func(ctx context.Context) {
			if err := r.s.gateTurn(ctx, r.alpha(), run, prNumber); err != nil {
				r.t.Errorf("gateTurn = %v, want nil", err)
			}
		})
	}

	for _, tc := range []struct {
		name string
		// see brings head3, already on the forge, to the loop.
		see func(r *mergeRig, run model.Run)
	}{
		{"GH-105_a_push_outside_the_scope_asks_and_never_merges", func(r *mergeRig, _ model.Run) {
			r.headSeen(projAlpha, headBranch)
		}},
		{"GH-105_a_push_outside_the_scope_that_a_gate_read_sees_first_asks_and_never_merges", gate},
		{"GH-105_a_push_outside_the_scope_before_done_pr_asks_and_never_merges", func(r *mergeRig, run model.Run) {
			r.report(run, donePR)
			r.until(r.runIn(run.ID, model.RunReported))
			r.headSeen(projAlpha, headBranch)
		}},
		{"GH-105_a_push_outside_the_scope_that_the_merge_reads_first_asks_and_never_merges", func(r *mergeRig, _ model.Run) {
			r.onLoop(func(ctx context.Context) {
				if err := r.s.startMerge(ctx, r.alpha(), "a1", true); err != nil {
					r.t.Errorf("startMerge = %v, want nil", err)
				}
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, sc, run := carriedGate(t, plainFiles)
			r.f.answer(headed(greenPR(), headThird))
			tc.see(r, run)
			passes(r)
			if !sc.scopedOn(headThird) {
				t.Error("fanin/scope never posted on head3")
			}
			if got := r.task("a1").State; got != model.TaskNeedsOwner {
				t.Fatalf("task = %s, want %s", got, model.TaskNeedsOwner)
			}
			if q := r.scopeQuestion("a1"); !slices.Equal(q.WidenPaths, plainFiles) {
				t.Errorf("widen_paths = %q, want %q", q.WidenPaths, plainFiles)
			}
			if got := r.startsAt(headThird); got != 0 {
				t.Errorf("gate starts on head3 = %d, want none", got)
			}
		})
	}

	t.Run("GH-105_a_push_inside_the_scope_is_checked_reports_the_run_and_merges", func(t *testing.T) {
		r, sc, run := carriedGate(t, nil)
		r.f.answer(headed(greenPR(), headThird))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskDone))
		if !sc.scopedOn(headThird) {
			t.Error("fanin/scope never posted on head3")
		}
		if got := r.startsAt(headThird); got != 1 {
			t.Errorf("gate starts on head3 = %d, want 1", got)
		}
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("run = %s, want %s", got, model.RunSucceeded)
		}
	})

	t.Run("GH-105_a_base_merge_of_fanind_on_the_gating_task_keeps_the_run_at_work", func(t *testing.T) {
		r, sc, run := carriedGate(t, nil)
		r.onLoop(func(context.Context) { r.s.madeMerge("a1", headThird) })
		r.f.answer(headed(pendingPR(), headThird))
		r.headSeen(projAlpha, headBranch)
		r.until(func() bool { return r.startsAt(headThird) == 1 })
		passes(r)
		if !sc.scopedOn(headThird) {
			t.Error("fanin/scope never posted on head3")
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want %s", got, model.RunWorking)
		}
		if got := r.toldOfHead(run); got != 1 {
			t.Errorf("head nudges = %d, want 1", got)
		}
	})

	t.Run("GH-105_a_head_seen_while_fanind_catches_the_branch_up_waits", func(t *testing.T) {
		r, sc, run := carriedGate(t, nil)
		r.onLoop(func(context.Context) { r.s.catchingUp["a1"] = true })
		r.f.answer(headed(pendingPR(), headThird))
		r.headSeen(projAlpha, headBranch)
		r.until(func() bool { return r.f.prReads() > 0 })
		r.drained()
		if got := r.task("a1").State; got != model.TaskGating || sc.scopedOn(headThird) {
			t.Errorf("task = %s, head3 scoped = %v, want gating and no scope check yet", got, sc.scopedOn(headThird))
		}
		r.onLoop(func(context.Context) {
			delete(r.s.catchingUp, "a1")
			r.s.madeMerge("a1", headThird)
		})
		r.headSeen(projAlpha, headBranch)
		r.until(func() bool { return r.startsAt(headThird) == 1 })
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("run = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("GH-105_a_gate_read_of_a_head_that_went_away_reads_the_gate_again", func(t *testing.T) {
		r, _, run := carriedGate(t, nil)
		r.f.answer(headed(greenPR(), headThird), headed(greenPR(), headSecond))
		gate(r, run)
		passes(r)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.startsAt(headThird); got != 0 {
			t.Errorf("gate starts on head3 = %d, want none", got)
		}
	})
}

// see SCENARIOS SC-6
func TestLeftScopeOfAMovedHead(t *testing.T) {
	parallel(t)
	// leave asks about head2, moves the PR to next while the question is open and answers "Leave as is".
	leave := func(t *testing.T, next forge.PR) (*mergeRig, model.OwnerQuestion) {
		r, _ := carriedRig(t, plainFiles, true, headSecond, nil)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		q := r.scopeQuestion("a1")
		r.drained()
		r.f.answer(next)
		answer(t, r.questions.(*owner.Service), "a1", q, "2")
		return r, q
	}
	askedAgain := func(r *mergeRig, first model.OwnerQuestion) {
		r.t.Helper()
		for range 3 {
			r.drained()
			r.advance(ReconcileEvery)
		}
		r.drained()
		if got := r.task("a1").State; got != model.TaskNeedsOwner {
			r.t.Fatalf("task = %s, want %s", got, model.TaskNeedsOwner)
		}
		again := r.scopeQuestion("a1")
		if again.ID == first.ID || again.Head != headThird || first.Head != headSecond {
			r.t.Errorf("scope questions about %q, then %q; want head2 and head3", first.Head, again.Head)
		}
		if !r.scopes.(*fakeScopes).scopedOn(headThird) {
			r.t.Error("fanin/scope never posted on head3")
		}
		if got := r.startsAt(headThird); got != 0 {
			r.t.Errorf("gate starts on head3 = %d, want none", got)
		}
	}

	t.Run("SC-6_a_head_pushed_while_the_question_was_open_is_checked_and_asked_again", func(t *testing.T) {
		r, q := leave(t, headed(pendingPR(), headThird))
		askedAgain(r, q)
	})

	t.Run("SC-6_a_slot_wait_never_merges_a_head_the_question_was_not_about", func(t *testing.T) {
		r, _ := carriedRig(t, plainFiles, true, headSecond, nil, func(r *mergeRig) {
			r.cfg.Projects[0].MaxParallel, r.cfg.Projects[0].MaxActivePRs = 1, 4
		})
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		q := r.scopeQuestion("a1")
		r.drained()
		r.addTask(ownerTask("a2"))
		r.until(r.runIn(RunID("a2", 1), model.RunWorking))
		r.f.answer(headed(greenPR(), headThird))
		answer(t, r.questions.(*owner.Service), "a1", q, "2")
		askedAgain(r, q)
	})

	t.Run("SC-6_a_question_answered_after_a_restart_keeps_its_head", func(t *testing.T) {
		r, _ := carriedRig(t, plainFiles, true, headSecond, nil)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		q := r.scopeQuestion("a1")
		r.drained()
		r.stop()
		var svc *owner.Service
		r.restartWith(func(*fakeRuntime) { svc = r.withOwner() })
		answer(t, svc, "a1", q, "2")
		r.until(func() bool { return r.startsAt(headSecond) == 1 })
		r.drained()
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions = %q, want one", got)
		}
	})
}
