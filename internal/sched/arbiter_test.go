package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/arbiter"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// preciseTest is the acceptance test the arbiter fake names.
const preciseTest = "TestPrecise_B1"

// fakeArbiter answers its rulings in turn and records what it was asked.
type fakeArbiter struct {
	mu      sync.Mutex
	rulings []arbiter.Result
	err     error
	inputs  []arbiter.Input
	// wait, when set, holds every ruling until it is closed.
	wait chan struct{}
}

func (a *fakeArbiter) Rule(ctx context.Context, _ config.Project, _ model.Run, in arbiter.Input) (arbiter.Result, error) {
	if a.wait != nil {
		select {
		case <-a.wait:
		case <-ctx.Done():
			return arbiter.Result{}, ctx.Err()
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.inputs = append(a.inputs, in)
	if a.err != nil {
		return arbiter.Result{}, a.err
	}
	i := len(a.inputs) - 1
	if i >= len(a.rulings) {
		return arbiter.Result{}, fmt.Errorf("fakeArbiter: no ruling %d scripted", i+1)
	}
	return a.rulings[i], nil
}

func (a *fakeArbiter) asked() []arbiter.Input {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]arbiter.Input(nil), a.inputs...)
}

func confirm(id string) arbiter.Ruling {
	return arbiter.Ruling{ID: id, Verdict: arbiter.VerdictConfirmed, Acceptance: "TestPrecise_" + id, Reason: "real"}
}

func ruled(independent bool, rs ...arbiter.Ruling) arbiter.Result {
	return arbiter.Result{Independent: independent, Rulings: rs}
}

// arbiterRig is a blocker rig whose project has the authority and the upgrade model, four runs per task and a
// fake arbiter; the i-th review returns rounds[i], and past the list the last one again.
func arbiterRig(t *testing.T, authority string, ar *fakeArbiter, rounds ...[]model.Blocker) *mergeRig {
	t.Helper()
	return arbiterRigRuns(t, authority, 4, ar, rounds...)
}

func arbiterRigRuns(t *testing.T, authority string, runs int, ar *fakeArbiter, rounds ...[]model.Blocker) *mergeRig {
	t.Helper()
	cfg := mergeConfig()
	p := &cfg.Projects[0]
	p.Arbiter = authority
	p.Budgets.MaxRunsPerTask = runs
	p.Budgets.FixRoundsPerRun = 6
	p.ModelRules = config.ModelRules{Upgrade: modelOpus}
	for len(rounds) < 8 {
		rounds = append(rounds, rounds[len(rounds)-1])
	}
	r, _ := blockerRigCfg(t, cfg, rounds...)
	r.arbiter = ar
	return r
}

// stall plays the rounds 1 to 3 of run on one stuck ledger; the third review escalates.
func (r *mergeRig) stall(run model.Run) {
	r.t.Helper()
	r.blockerRound(run, 1)
	r.blockerRound(run, 2)
	r.f.answer(noReviewPR("h3"))
	r.report(run, donePR)
}

// stallAgain plays two more stuck rounds of run, the heads first and first+1; the second escalates.
func (r *mergeRig) stallAgain(run model.Run, first int) {
	r.t.Helper()
	r.f.answer(noReviewPR(fmt.Sprintf("h%d", first)))
	r.redRound(run, 1)
	r.f.answer(noReviewPR(fmt.Sprintf("h%d", first+1)))
	r.report(run, donePR)
}

func (r *mergeRig) ledgerOf(pr int) []model.Blocker {
	r.t.Helper()
	l, _, err := r.st.BlockerLedger(r.t.Context(), projAlpha, pr)
	if err != nil {
		r.t.Fatal(err)
	}
	return l
}

func (r *mergeRig) queuedFollowUps() []model.Task {
	r.t.Helper()
	tasks, err := r.st.ProjectTasks(r.t.Context(), projAlpha)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []model.Task
	for _, task := range tasks {
		if task.State == model.TaskQueued && strings.HasPrefix(task.Title, store.FollowUpTitle) {
			out = append(out, task)
		}
	}
	return out
}

func (r *mergeRig) openQuestion(id model.TaskID) model.OwnerQuestion {
	r.t.Helper()
	qs, err := r.st.TaskQuestions(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, q := range qs {
		if q.Kind == model.QuestionBlocker && q.AnsweredAt.IsZero() {
			return q
		}
	}
	r.t.Fatalf("no open blocker question of %s in %+v", id, qs)
	return model.OwnerQuestion{}
}

func stuck3() []model.Blocker {
	return []model.Blocker{openBlocker("B1", model.BlockerMustFix),
		withImpact(openBlocker("B2", model.BlockerMustFix), model.ImpactWrongBehaviour),
		withImpact(openBlocker("B3", model.BlockerMustFix), model.ImpactDataLoss)}
}

// see SCENARIOS OC-35
func TestArbiterFirstRung(t *testing.T) {
	parallel(t)
	t.Run("OC-35_a_stalled_ledger_goes_to_the_arbiter_then_a_fresh_worker_on_the_upgrade_model_with_the_ledger", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}
		r := arbiterRig(t, "recommend", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		spec := r.startSpec(AgentName("a1", 2))
		if spec.Model != modelOpus {
			t.Errorf("fresh worker model = %q, want the upgrade model %q", spec.Model, modelOpus)
		}
		for _, want := range []string{"B1", preciseTest, "arbiter"} {
			if !strings.Contains(spec.Prompt, want) {
				t.Errorf("fresh worker prompt lacks %q:\n%s", want, spec.Prompt)
			}
		}
		if got := r.run(run.ID).State; got != model.RunRolledOver {
			t.Errorf("run 1 state = %s, want %s", got, model.RunRolledOver)
		}
		if got := r.task("a1").State; got == model.TaskNeedsOwner {
			t.Errorf("task state = %s, want the arbiter and a fresh worker before the owner", got)
		}
		if n := len(r.events("a1", model.EventArbiterRuled)); n != 1 {
			t.Errorf("arbiter_ruled events = %d, want 1", n)
		}
		if got := r.ledgerOf(42)[0].Acceptance; got != preciseTest {
			t.Errorf("ledger acceptance = %q, want the arbiter's precise test", got)
		}
		in := ar.asked()
		if len(in) != 1 || len(in[0].Ledger) != 1 || in[0].Base == "" || in[0].Task == "" {
			t.Errorf("arbiter input = %+v, want the task, base and ledger", in)
		}
	})
}

// see SCENARIOS OC-32
func TestArbiterAuthority(t *testing.T) {
	parallel(t)
	two := []model.Blocker{withImpact(openBlocker("B1", model.BlockerMustFix), model.ImpactSecurity),
		withImpact(openBlocker("B2", model.BlockerMustFix), model.ImpactWrongBehaviour)}
	down := arbiter.Ruling{ID: "B2", Verdict: arbiter.VerdictDowngraded, Reason: "style only"}
	t.Run("OC-32_decide_downgrades_logs_and_queues_a_follow_up_task", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"), down)}}
		r := arbiterRig(t, "decide", ar, two)
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if q := r.queuedFollowUps(); len(q) != 1 || !strings.Contains(q[0].Title, "fix B2") {
			t.Fatalf("queued follow-ups = %+v, want one for B2", q)
		}
		if got := r.ledgerOf(42)[1].Class; got != model.BlockerFollowUp {
			t.Errorf("B2 class = %s, want follow-up", got)
		}
		d := r.events("a1", model.EventArbiterRuled)
		if len(d) != 1 || !strings.Contains(d[0], "downgraded B2") {
			t.Errorf("arbiter_ruled events = %q, want the logged downgrade of B2", d)
		}
	})
	t.Run("OC-32_a_downgrade_queues_a_task_only_with_an_impact", func(t *testing.T) {
		round := []model.Blocker{openBlocker("B1", model.BlockerMustFix), openBlocker("N1", model.BlockerMustFix)}
		rulings := []arbiter.Ruling{confirm("B1"), {ID: "N1", Verdict: arbiter.VerdictDowngraded, Reason: "nit"}}
		var want []string
		for _, impact := range model.AllBlockerImpacts {
			round = append(round, withImpact(openBlocker(string(impact), model.BlockerMustFix), impact))
			rulings = append(rulings, arbiter.Ruling{ID: string(impact), Verdict: arbiter.VerdictDowngraded, Reason: "outside"})
			want = append(want, string(impact))
		}
		r := arbiterRig(t, "decide", &fakeArbiter{rulings: []arbiter.Result{ruled(false, rulings...)}}, round)
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		if diff := cmp.Diff(want, r.followUpIDs()); diff != "" {
			t.Errorf("queued follow-ups (-want +got):\n%s", diff)
		}
		if !r.droppedLine(FollowUpNoImpactLog, 1) {
			t.Errorf("logs lack one dropped follow-up:\n%s", r.logs)
		}
		if got := r.ledgerOf(42)[1].Class; got != model.BlockerFollowUp {
			t.Errorf("N1 class = %s, want follow-up in the ledger", got)
		}
	})
	t.Run("OC-32_recommend_parks_a_downgrade_as_a_recommendation_and_changes_nothing", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"), down)}}
		r := arbiterRig(t, "recommend", ar, two)
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.taskIn("a1", model.TaskPaused))
		q := r.openQuestion("a1")
		if !strings.Contains(q.Question, "B2") || !strings.Contains(q.Question, "style only") {
			t.Errorf("question = %q, want the downgrade of B2 with its reason", q.Question)
		}
		if q.Recommended != 1 {
			t.Errorf("recommended option = %d, want 1 (accept) for a downgrade", q.Recommended)
		}
		if got := r.ledgerOf(42)[1].Class; got != model.BlockerMustFix {
			t.Errorf("B2 class = %s, want must-fix: recommend changes no class", got)
		}
		if n := len(r.queuedFollowUps()); n != 0 {
			t.Errorf("queued follow-ups = %d, want none under recommend", n)
		}
	})
	t.Run("OC-32_decide_with_every_blocker_downgraded_goes_on_without_a_new_worker_and_never_sets_ready", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false,
			arbiter.Ruling{ID: "B1", Verdict: arbiter.VerdictDowngraded, Reason: "nit"}, down)}}
		r := arbiterRig(t, "decide", ar, two)
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.hasEvent("a1", model.EventArbiterRuled))
		if n := len(r.queuedFollowUps()); n != 2 {
			t.Errorf("queued follow-ups = %d, want 2", n)
		}
		for _, b := range r.ledgerOf(42) {
			if b.Status != model.BlockerOpen {
				t.Errorf("blocker %s status = %s; only a review sets one done", b.ID, b.Status)
			}
		}
		if got := len(r.rt.starts()); got != 1 {
			t.Errorf("worker starts = %d, want only run 1", got)
		}
	})
}

// see SCENARIOS OC-36
func TestArbiterOwnerDecision(t *testing.T) {
	parallel(t)
	t.Run("OC-36_an_owner_decision_ruling_parks_the_PR_with_the_concrete_point", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false,
			arbiter.Ruling{ID: "B1", Verdict: arbiter.VerdictOwnerDecision, Reason: tasteReason})}}
		r := arbiterRig(t, "decide", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.taskIn("a1", model.TaskPaused))
		q := r.openQuestion("a1")
		if !strings.Contains(q.Question, "B1") || !strings.Contains(q.Question, tasteReason) {
			t.Errorf("question = %q, want the blocker and the arbiter's reason", q.Question)
		}
		if d := r.lastDetail("a1"); !strings.Contains(d, ArbiterParkedDetail) {
			t.Errorf("task detail = %q, want %q", d, ArbiterParkedDetail)
		}
	})
}

// see SCENARIOS OC-33
func TestArbiterLadder(t *testing.T) {
	parallel(t)
	t.Run("OC-33_fresh_worker_then_split_of_independent_parts_then_park", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{
			ruled(true, confirm("B1"), confirm("B2"), confirm("B3")),
			ruled(true, confirm("B1"), confirm("B2"), confirm("B3")),
			ruled(false, confirm("B1"))}}
		r := arbiterRig(t, "recommend", ar, stuck3())
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		run2 := r.run(RunID("a1", 2))
		r.stallAgain(run2, 4)
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		q := r.queuedFollowUps()
		if len(q) != 2 || !strings.Contains(q[0].Title+q[1].Title, "fix B2") ||
			!strings.Contains(q[0].Title+q[1].Title, "fix B3") {
			t.Fatalf("split follow-ups = %+v, want B2 and B3", q)
		}
		l := r.ledgerOf(42)
		if l[0].Class != model.BlockerMustFix || l[1].Class != model.BlockerFollowUp || l[2].Class != model.BlockerFollowUp {
			t.Errorf("ledger classes after the split = %s %s %s, want must-fix and two follow-ups", l[0].Class,
				l[1].Class, l[2].Class)
		}
		// Round 6 is the round cap, so the first review of run 3 escalates.
		r.f.answer(noReviewPR("h6"))
		r.report(r.run(RunID("a1", 3)), donePR)
		r.until(r.taskIn("a1", model.TaskPaused))
		pq := r.openQuestion("a1")
		if !strings.Contains(pq.Question, "B1") || !strings.Contains(pq.Question, preciseTest) || pq.Recommended != 0 {
			t.Errorf("park question = %+v, want B1 with the arbiter's acceptance test and fix recommended", pq)
		}
		if d := r.lastDetail("a1"); !strings.Contains(d, ArbiterParkedDetail) {
			t.Errorf("task detail = %q, want %q", d, ArbiterParkedDetail)
		}
		if n := len(ar.asked()); n != 3 {
			t.Errorf("arbiter runs = %d, want 3", n)
		}
	})

	t.Run("VF-64_a_split_never_splits_off_fanind's_own_blocker", func(t *testing.T) {
		fm := featureMapBlocker()
		l := []model.Blocker{openBlocker("B1", model.BlockerMustFix), fm,
			withImpact(openBlocker("B3", model.BlockerMustFix), model.ImpactDataLoss)}
		all := ruled(true, confirm("B1"), confirm(fm.ID), confirm("B3"))
		r := arbiterRig(t, "recommend", &fakeArbiter{rulings: []arbiter.Result{all, all}}, l)
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.stallAgain(r.run(RunID("a1", 2)), 4)
		r.until(r.runIn(RunID("a1", 3), model.RunWorking))
		if q := r.queuedFollowUps(); len(q) != 1 || !strings.Contains(q[0].Title, "fix B3") {
			t.Errorf("split follow-ups = %+v, want B3 only", q)
		}
		if got := r.ledgerOf(42)[1]; got.ID != fm.ID || got.Class != model.BlockerMustFix || !got.Open() {
			t.Errorf("fanind's blocker after the split = %+v, want it open and must-fix", got)
		}
	})

	t.Run("OC-33_parts_without_an_impact_keep_blocking_and_park", func(t *testing.T) {
		l := []model.Blocker{openBlocker("B1", model.BlockerMustFix), openBlocker("B2", model.BlockerMustFix)}
		both := ruled(true, confirm("B1"), confirm("B2"))
		r := arbiterRig(t, "recommend", &fakeArbiter{rulings: []arbiter.Result{both, both}}, l)
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.stallAgain(r.run(RunID("a1", 2)), 4)
		r.until(r.taskIn("a1", model.TaskPaused))
		if got := r.queuedFollowUps(); len(got) != 0 {
			t.Errorf("follow-ups = %+v, want none", got)
		}
		if got := r.ledgerOf(42)[1].Class; got != model.BlockerMustFix {
			t.Errorf("B2 class = %s, want must-fix: a split never drops a confirmed blocker", got)
		}
	})

	t.Run("OC-33_dependent_parts_skip_the_split_and_park", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{
			ruled(false, confirm("B1"), confirm("B2"), confirm("B3")),
			ruled(false, confirm("B1"), confirm("B2"), confirm("B3"))}}
		r := arbiterRig(t, "recommend", ar, stuck3())
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		r.stallAgain(r.run(RunID("a1", 2)), 4)
		r.until(r.taskIn("a1", model.TaskPaused))
		if n := len(r.queuedFollowUps()); n != 0 {
			t.Errorf("follow-ups = %d, want none without a split", n)
		}
	})

	t.Run("OC-33_the_fresh_run_is_gated_while_the_old_run's_re-gate_is_still_in_flight", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"), confirm("B2"), confirm("B3"))},
			wait: make(chan struct{})}
		r := arbiterRig(t, "recommend", ar, stuck3())
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.blockerRound(run, 2)
		held, release := r.f.holdRead(func(pr forge.PR) bool {
			return pr.HeadSHA == "h3" && len(pr.Checks) > 1 && pr.Checks[1].State == forge.CheckFailure
		})
		r.f.answer(noReviewPR("h3"))
		r.report(run, donePR)
		r.await(held)
		close(ar.wait)
		r.until(r.runIn(RunID("a1", 2), model.RunWorking))
		run2 := r.run(RunID("a1", 2))
		r.f.answer(noReviewPR("h4"))
		r.report(run2, donePR)
		r.onLoopUntil(func() bool { return r.s.busy["a1"] == turnAgain })
		release()
		r.onLoopUntil(func() bool { return r.s.busy["a1"] != turnAgain })
		nudges := func() int { return len(r.rt.sent(run2.Worker.Agent)) }
		r.untilOff(func() bool { return nudges() > 0 || r.idle.Load() && r.s.background.Load() == 0 })
		if n := nudges(); n != 1 {
			t.Errorf("nudges of the fresh run = %d, want 1: its report is gated once the old re-gate ends", n)
		}
	})

	t.Run("OC-33_a_task_with_no_run_left_parks_after_the_first_ruling", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}
		r := arbiterRigRuns(t, "recommend", 1, ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.taskIn("a1", model.TaskPaused))
		if q := r.openQuestion("a1"); !strings.Contains(q.Question, preciseTest) {
			t.Errorf("question = %q, want the arbiter's acceptance test", q.Question)
		}
	})
}

// see SCENARIOS OC-34
func TestArbiterDispute(t *testing.T) {
	parallel(t)
	t.Run("OC-34_a_disputed_blocker_goes_to_the_arbiter_before_any_stall", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}
		r := arbiterRig(t, "recommend", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.blockerRound(run, 1)
		r.f.answer(noReviewPR("h2"))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 42, Text: "B1: disputed: the rule does not apply"})
		r.until(r.hasEvent("a1", model.EventArbiterRuled))
		in := ar.asked()
		if len(in) != 1 || !strings.Contains(in[0].Claim, "B1: disputed") {
			t.Fatalf("arbiter input = %+v, want the worker's dispute as its position", in)
		}
		if got := r.ledgerOf(42)[0].Acceptance; got != preciseTest {
			t.Errorf("ledger acceptance = %q, want the arbiter's precise test", got)
		}
		if got := len(r.rt.starts()); got != 1 {
			t.Errorf("worker starts = %d, want the same worker: a confirmed dispute is no escalation", got)
		}
	})
}

// see SCENARIOS OC-34
func TestArbiterDisputeBeforeReport(t *testing.T) {
	parallel(t)
	t.Run("OC-34_a_review_landing_before_the_report_is_no_dispute_and_the_next_round_sees_it", func(t *testing.T) {
		ar := &fakeArbiter{rulings: []arbiter.Result{ruled(false, confirm("B1"))}}
		r := arbiterRig(t, "recommend", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		var err error
		r.onLoop(func(ctx context.Context) {
			out := ReviewOutcome{Head: "h1", Verdict: model.ReviewNotReady,
				Blockers: []model.Blocker{openBlocker("B1", model.BlockerMustFix)}}
			err = r.s.reviewPosted(ctx, r.alpha(), run, 42, out)
		})
		if err != nil {
			t.Fatalf("reviewPosted: %v", err)
		}
		if n := len(ar.asked()); n != 0 {
			t.Fatalf("arbiter runs = %d, want none without a reported dispute", n)
		}
		r.f.answer(noReviewPR("h2"))
		r.report(run, model.Result{Kind: model.ResultDonePR, PR: 42, Text: "B1: disputed: the rule does not apply"})
		r.until(r.hasEvent("a1", model.EventArbiterRuled))
	})
}

// see SCENARIOS OC-37
func TestArbiterFailsClosed(t *testing.T) {
	parallel(t)
	t.Run("OC-37_an_arbiter_that_fails_leaves_the_escalation_to_the_owner", func(t *testing.T) {
		ar := &fakeArbiter{err: errors.New("arbiter down")}
		r := arbiterRig(t, "decide", ar, []model.Blocker{openBlocker("B1", model.BlockerMustFix)})
		r.start()
		run := r.startPR("a1", "")
		r.stall(run)
		r.until(r.taskIn("a1", model.TaskNeedsOwner))
		if d := r.lastDetail("a1"); !strings.Contains(d, NoProgressDetail) || !strings.Contains(d, "arbiter down") {
			t.Errorf("task detail = %q, want the stall and the arbiter's error", d)
		}
		if diff := cmp.Diff(0, len(r.events("a1", model.EventArbiterRuled))); diff != "" {
			t.Errorf("arbiter_ruled events (-want +got):\n%s", diff)
		}
	})
}
