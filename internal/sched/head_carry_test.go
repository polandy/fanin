package sched

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/hygiene"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

const (
	headThird = "head3"
	headNudge = "nudge-head-moved"
)

// carriedRig is a scoped PR task whose review red on head1 was handed over cold: run 2 works and origin already has
// remote, the head run 1 pushed last. files are the PR's files from then on; guarded makes docs a guard path.
func carriedRig(t *testing.T, files []string, guarded bool, remote string, remoteErr error, opts ...func(*mergeRig)) (*mergeRig, model.Run) {
	t.Helper()
	cfg := coldConfig()
	cfg.Projects[0].ScopeAutoWiden = true
	cfg.Projects[0].Budgets.State = testStateBudgets
	if guarded {
		cfg.Projects[0].Quality = guardConfig().Projects[0].Quality
	}
	r := prRig(t, cfg, headed(pendingPR(), headFirst))
	r.withOwner()
	sc := newFakeScopes()
	sc.state = forge.StatusSuccess
	r.scopes = sc
	r.branches = &fakeBranchWork{rt: r.rt, remote: remote, remoteErr: remoteErr}
	for _, o := range opts {
		o(r)
	}
	r.start()
	run := r.startScoped("a1", widenBase)
	r.withContext(run.ID, bigContext)
	r.report(run, donePR)
	r.until(r.taskIn("a1", model.TaskGating))
	r.noBackground()
	r.f.answer(headed(reviewRedPR(), headFirst))
	r.advance(pastTTL)
	fresh := RunID("a1", 2)
	r.until(r.runIn(fresh, model.RunWorking))
	r.drained()
	sc.mu.Lock()
	sc.stateFor = func(allowed []string) forge.StatusState {
		if len(scope.Outside(allowed, files)) == 0 {
			return forge.StatusSuccess
		}
		return forge.StatusFailure
	}
	sc.mu.Unlock()
	r.f.mu.Lock()
	r.f.files = files
	r.f.mu.Unlock()
	return r, r.run(fresh)
}

// setReport makes every later repair answer rep.
func (f *fakeHygiene) setReport(rep hygiene.Report) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rep = rep
}

// setErr makes every later repair fail with err.
func (f *fakeHygiene) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// startsAt counts the gate starts of a1 on head sha.
func (r *mergeRig) startsAt(sha string) int {
	n := 0
	for _, d := range r.events("a1", model.EventGateStarted) {
		if d == headAt(prNumber, sha) {
			n++
		}
	}
	return n
}

// toldOfHead counts the nudges that told run of the head it did not push.
func (r *mergeRig) toldOfHead(run model.Run) int {
	n := 0
	for _, ev := range r.fullEvents("a1", model.EventWorkerNudged) {
		if ev.RunID == run.ID && ev.Detail == headNudge {
			n++
		}
	}
	return n
}

// wantNoQuestion checks that nobody was asked about a1 and it was never flagged.
func (r *mergeRig) wantNoQuestion() {
	r.t.Helper()
	for _, typ := range []model.EventType{model.EventQuestionAsked, model.EventUndriven, model.EventBudgetExceeded} {
		if got := r.events("a1", typ); len(got) != 0 {
			r.t.Errorf("%s events = %q, want none", typ, got)
		}
	}
}

// see SCENARIOS GH-105
func TestCarriedHead(t *testing.T) {
	parallel(t)
	t.Run("GH-105_a_head_the_previous_run_pushed_is_gated_after_a_widening_and_the_fresh_run_works_on", func(t *testing.T) {
		r, run := carriedRig(t, plainFiles, false, headSecond, nil)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		for range 4 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		if got := r.startsAt(headSecond); got != 1 {
			t.Errorf("gate starts on head2 = %d, want 1; all %q", got, r.events("a1", model.EventGateStarted))
		}
		if got := len(r.events("a1", model.EventScopeWidened)); got != 1 {
			t.Errorf("scope_widened events = %d, want 1", got)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("fresh run = %s, want %s", got, model.RunWorking)
		}
		if got := r.toldOfHead(run); got != 1 {
			t.Errorf("head nudges = %d, want 1", got)
		}
		if got := r.rt.sent(run.Worker.Agent); len(got) != 1 || !strings.Contains(got[0], headSecond) {
			t.Errorf("prompts to the fresh run = %q, want one naming head2", got)
		}
		r.wantNoQuestion()
	})

	t.Run("GH-105_a_head_the_fresh_run_pushed_itself_still_reports_it", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, headSecond, nil)
		r.f.answer(headed(pendingPR(), headThird))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		if got := r.run(run.ID).State; got != model.RunReported {
			t.Errorf("fresh run = %s, want %s", got, model.RunReported)
		}
		if got := r.toldOfHead(run); got != 0 {
			t.Errorf("head nudges = %d, want none", got)
		}
	})

	t.Run("GH-105_an_unread_start_head_is_logged_and_the_head_counts_as_the_runs_own", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, "", errors.New("origin down"))
		r.until(r.logged("sched: head at the run's start unread; a head seen now counts as its push"))
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		if got := r.run(run.ID).State; got != model.RunReported {
			t.Errorf("fresh run = %s, want %s", got, model.RunReported)
		}
	})

	t.Run("GH-105_the_start_head_survives_a_restart", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, headSecond, nil)
		r.restart()
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("fresh run = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("GH-105_a_green_carried_head_merges_and_ends_the_working_run", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, headSecond, nil)
		r.f.answer(headed(greenPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskDone))
		if got := r.run(run.ID).State; got != model.RunSucceeded {
			t.Errorf("fresh run = %s, want %s", got, model.RunSucceeded)
		}
	})

	t.Run("GH-105_a_red_carried_head_nudges_the_working_run_and_never_replaces_it", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, headSecond, nil)
		r.withContext(run.ID, bigContext)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		r.noBackground()
		r.f.answer(headed(reviewRedPR(), headSecond))
		r.advance(pastTTL)
		r.until(r.taskIn("a1", model.TaskRunning))
		r.drained()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("fresh run = %s, want %s", got, model.RunWorking)
		}
		if got := r.events("a1", model.EventWorkerNudged); !slices.Contains(got, "nudge-review") {
			t.Errorf("nudges = %q, want the review nudge", got)
		}
	})

	t.Run("GH-105_a_red_carried_head_never_replaces_a_stalled_run", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, headSecond, nil)
		r.withContext(run.ID, bigContext)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunStalled, "")
		})
		r.noBackground()
		r.f.answer(headed(reviewRedPR(), headSecond))
		r.advance(pastTTL)
		r.until(r.taskIn("a1", model.TaskRunning))
		r.drained()
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("fresh run = %s, want %s", got, model.RunWorking)
		}
	})

	t.Run("GH-105_PH-15_a_forge_outage_on_a_carried_head_asks_once_at_the_bound", func(t *testing.T) {
		const outage = 5 * time.Minute
		hy := &fakeHygiene{}
		r, run := carriedRig(t, nil, false, headSecond, nil, func(r *mergeRig) {
			r.hygiene = hy
			r.cfg.Projects[0].Gate.NetworkOutage = config.Duration(outage)
		})
		hy.setErr(errForgeNet)
		r.f.answer(headed(pendingPR(), headSecond))
		began := r.clk.Now()
		r.headSeen(projAlpha, headBranch)
		asked := func() bool { return r.task("a1").State == model.TaskNeedsOwner }
		for range 20 {
			r.drained()
			if asked() {
				break
			}
			if _, armed := r.timers("a1")[TimerHeadRetry]; armed {
				r.nextHeadRetry()
			} else {
				r.advance(ReconcileEvery)
			}
		}
		if !asked() {
			t.Fatalf("not asked %s into the outage, want the question at the %s bound", r.clk.Now().Sub(began), outage)
		}
		if got := r.clk.Now().Sub(began); got != outage {
			t.Errorf("asked %s into the outage, want at the %s bound", got, outage)
		}
		for range 3 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		if got := r.questionsOf("a1"); got != 1 {
			t.Errorf("open questions = %d, want 1", got)
		}
		if got := r.toldOfHead(run); got != 1 {
			t.Errorf("head nudges = %d, want 1", got)
		}
	})

	t.Run("GH-105_done_pr_of_the_fresh_run_starts_no_second_turn", func(t *testing.T) {
		r, run := carriedRig(t, nil, false, headSecond, nil)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		r.report(run, donePR)
		r.drained()
		if got := r.startsAt(headSecond); got != 1 {
			t.Errorf("gate starts on head2 = %d, want 1", got)
		}
		if got := r.run(run.ID).State; got != model.RunReported {
			t.Errorf("fresh run = %s, want %s", got, model.RunReported)
		}
	})

	t.Run("GH-105_a_scope_left_as_is_gates_the_carried_head_red_without_a_second_question", func(t *testing.T) {
		r, _ := carriedRig(t, plainFiles, true, headSecond, nil)
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		q := r.checkRefused("a1", plainFiles, scope.RefusedGuard)
		answer(t, r.questions.(*owner.Service), "a1", q, "2")
		r.until(func() bool { return r.startsAt(headSecond) == 1 })
		r.drained()
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions = %q, want one", got)
		}
	})

	t.Run("GH-105_a_base_merge_of_fanind_keeps_the_head_carried", func(t *testing.T) {
		r, run := carriedRig(t, plainFiles, true, headSecond, nil, func(r *mergeRig) {
			r.hygiene = &fakeHygiene{}
		})
		r.hygiene.(*fakeHygiene).setReport(hygiene.Report{Merged: true, Commit: headThird})
		r.f.answer(headed(pendingPR(), headSecond), headed(pendingPR(), headThird))
		r.headSeen(projAlpha, headBranch)
		q := r.checkRefused("a1", plainFiles, scope.RefusedGuard)
		answer(t, r.questions.(*owner.Service), "a1", q, "1")
		r.until(r.taskIn("a1", model.TaskGating))
		r.drained()
		if got := r.startsAt(headThird); got != 1 {
			t.Errorf("gate starts on head3 = %d, want 1", got)
		}
		if got := r.run(run.ID).State; got != model.RunWorking {
			t.Errorf("fresh run = %s, want %s", got, model.RunWorking)
		}
		if got := r.ownMergeEvents(); len(got) == 0 || got[0] != headSecond+" "+headThird {
			t.Errorf("own merges = %q, want head3 on head2 first", got)
		}
	})
}

// see SCENARIOS GH-39, GH-104
func TestHeadTurnAlwaysStarts(t *testing.T) {
	parallel(t)
	t.Run("GH-104_a_pushed_head_whose_scope_is_widened_starts_its_gate_once", func(t *testing.T) {
		cfg := widenConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r, sc := widenRig(t, cfg, nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.reviewRound(run, 1)
		r.drained()
		sc.mu.Lock()
		sc.stateFor = func(allowed []string) forge.StatusState {
			if len(scope.Outside(allowed, plainFiles)) == 0 {
				return forge.StatusSuccess
			}
			return forge.StatusFailure
		}
		sc.mu.Unlock()
		r.f.mu.Lock()
		r.f.files = plainFiles
		r.f.mu.Unlock()
		r.f.answer(headed(pendingPR(), headSecond))
		r.headSeen(projAlpha, headBranch)
		r.until(r.taskIn("a1", model.TaskGating))
		for range 3 {
			r.advance(ReconcileEvery)
			r.drained()
		}
		if got := r.startsAt(headSecond); got != 1 {
			t.Errorf("gate starts on head2 = %d, want 1", got)
		}
		r.wantNoQuestion()
	})

	t.Run("GH-104_the_next_pass_drives_a_head_whose_turn_ended_without_a_gate", func(t *testing.T) {
		r, run := pushedRig(t)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunReported, HeadDetail)
		})
		r.quiet()
		r.f.answer(headed(pendingPR(), headSecond))
		r.onLoop(func(context.Context) { r.s.heads.moving["a1"], r.s.heads.owed["a1"] = headSecond, true })
		r.advance(ReconcileEvery)
		r.gateStarts(2)
		r.wantGateStarts(2)
	})

	t.Run("GH-104_an_armed_head_retry_keeps_the_turn", func(t *testing.T) {
		r, run := pushedRig(t)
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			if err := tx.SetRunState(ctx, run.ID, model.RunReported, HeadDetail); err != nil {
				return err
			}
			_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: TimerHeadRetry,
				DueAt: r.clk.Now().Add(time.Hour)})
			return err
		})
		r.quiet()
		r.f.answer(headed(pendingPR(), headSecond))
		r.onLoop(func(context.Context) { r.s.heads.moving["a1"], r.s.heads.owed["a1"] = headSecond, true })
		reads := r.f.prReads()
		r.headSeen(projAlpha, headBranch)
		r.until(func() bool { return r.f.prReads() > reads })
		r.noBackground()
		r.wantGateStarts(1)
	})

	t.Run("GH-104_a_head_sent_back_for_a_rule_is_not_checked_again_each_pass", func(t *testing.T) {
		hy := &fakeHygiene{}
		cfg := mergeConfig()
		cfg.Projects[0].Gate = gateConfig().Projects[0].Gate
		r := prRig(t, cfg)
		r.hygiene = hy
		r.start()
		run := r.startPR("a1", "")
		r.reviewRound(run, 1)
		hy.setReport(hygiene.Report{Violations: []string{"set the title"}})
		r.f.answer(headed(pendingPR(), headSecond))
		for range 3 {
			r.advance(ReconcileEvery)
			r.quiet()
			r.noBackground()
		}
		nudges := r.events("a1", model.EventWorkerNudged)
		if diff := cmp.Diff([]string{"nudge-review", "nudge-hygiene"}, nudges); diff != "" {
			t.Errorf("nudges (-want +got):\n%s", diff)
		}
	})
}

// see SCENARIOS WD-37
func TestReportedRunWithAWorkingAgent(t *testing.T) {
	parallel(t)
	setup := func(t *testing.T) (*mergeRig, model.Run) {
		cfg := guardConfig()
		cfg.Projects[0].Budgets.State = testStateBudgets
		r, _ := widenRig(t, cfg, nil)
		r.withOwner()
		r.start()
		run := r.startScoped("a1", widenBase)
		r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventWorking})
		r.tx(func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, run.ID, model.RunReported, "")
		})
		r.drained()
		return r, run
	}
	passes := func(r *mergeRig) {
		for range 5 {
			r.advance(ReconcileEvery)
			r.drained()
		}
	}
	t.Run("WD-37_a_working_agent_is_waited_for_and_nobody_is_asked", func(t *testing.T) {
		r, _ := setup(t)
		passes(r)
		r.wantNoQuestion()
		if _, ok := r.timers("a1")[TimerStateBudget]; !ok {
			t.Error("no state budget armed, want the wait to look again")
		}
	})
	t.Run("WD-37_the_question_comes_once_the_agent_stops", func(t *testing.T) {
		r, run := setup(t)
		passes(r)
		r.send(run.Worker.Agent, runtime.RunEvent{Type: runtime.RunEventIdle})
		passes(r)
		if got := r.events("a1", model.EventBudgetExceeded); len(got) != 1 {
			t.Errorf("budget_exceeded events = %q, want one", got)
		}
	})
}
