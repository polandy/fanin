package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/prompt"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/scope"
	"github.com/polandy/fanin/internal/store"
)

// scopeQ, toolQ and permQ name the three open questions of one run in an answer order.
const (
	scopeQ = "scope"
	toolQ  = "tool"
	permQ  = "permission"
)

// threeQuestions reports run a1-1 blocked on a refused push, which raises fanind's scope question, then opens a
// worker tool question and a permission question on the same run; it returns the questions by name.
func (r *mergeRig) threeQuestions(svc *owner.Service) (model.Run, map[string]model.OwnerQuestion) {
	r.t.Helper()
	run := r.pushRefused(plainFiles)
	qs := map[string]model.OwnerQuestion{scopeQ: r.checkRefused("a1", plainFiles, scope.RefusedGuard)}
	for _, q := range []model.OwnerQuestion{
		{Cause: model.StopOther, TaskID: "a1", RunID: run.ID, Project: projAlpha, Kind: model.QuestionTool, Question: "alpha: which name?",
			Options: []model.Option{{Label: "short"}, {Label: "long"}}},
		{Cause: model.StopOther, TaskID: "a1", RunID: run.ID, Project: projAlpha, Kind: model.QuestionPermission,
			Question: "alpha: may I run make ci?", Options: []model.Option{{Label: "Yes"}, {Label: "No"}}},
	} {
		id, err := svc.AskRun(r.t.Context(), q)
		if err != nil {
			r.t.Fatal(err)
		}
		q.ID = id
		qs[string(q.Kind)] = q
	}
	r.drained()
	return r.run(run.ID), qs
}

// workingAgain reports whether run has a run_state event back to working after its report.
func (r *mergeRig) workingAgain(run model.Run) bool {
	r.t.Helper()
	for _, ev := range r.fullEvents(run.TaskID, model.EventRunState) {
		if ev.RunID == run.ID && ev.Attrs[model.AttrRunFrom] == string(model.RunReported) &&
			ev.Attrs[model.AttrRunState] == string(model.RunWorking) {
			return true
		}
	}
	return false
}

// see SCENARIOS SC-19
func TestScopeWidenResumesTheRun(t *testing.T) {
	parallel(t)
	orders := [][]string{
		{scopeQ, toolQ, permQ}, {scopeQ, permQ, toolQ}, {toolQ, scopeQ, permQ},
		{toolQ, permQ, scopeQ}, {permQ, scopeQ, toolQ}, {permQ, toolQ, scopeQ},
	}
	for _, order := range orders {
		t.Run("SC-19_widen_then_done_pr_gates_answered_"+strings.Join(order, "_"), func(t *testing.T) {
			r, _ := widenRig(t, guardConfig(), nil)
			svc := r.withOwner()
			rep := report.New(r.st, r.clk, slog.New(slog.DiscardHandler))
			run, qs := r.threeQuestions(svc)
			for _, name := range order {
				answer(t, svc, "a1", qs[name], "1")
				r.drained()
			}
			if got := r.run(run.ID).State; got != model.RunWorking {
				t.Fatalf("run state = %s, want %s", got, model.RunWorking)
			}
			if !r.workingAgain(run) {
				t.Fatalf("run_state events %q, want one from reported back to working", r.events("a1", model.EventRunState))
			}
			if got := r.nudgedWith(run, 1); !strings.Contains(got, readmeFile) {
				t.Errorf("nudge = %q, want it to name %s", got, readmeFile)
			}
			if err := rep.Report(t.Context(), run.ID, string(run.Token), donePR); err != nil {
				t.Fatalf("report done_pr: %v", err)
			}
			r.until(r.hasEvent("a1", model.EventGateStarted))
			r.drained()
			if got := r.events("a1", model.EventLateResult); len(got) != 0 {
				t.Errorf("late_result %q, want none", got)
			}
			if got := r.run(run.ID).Result; got == nil || got.Kind != model.ResultDonePR {
				t.Errorf("run result = %+v, want done_pr", got)
			}
		})
	}

	leaves := [][]string{{scopeQ, toolQ, permQ}, {toolQ, permQ, scopeQ}}
	for _, order := range leaves {
		t.Run("SC-19_leave_as_is_never_sends_the_run_back_answered_"+strings.Join(order, "_"), func(t *testing.T) {
			r, _ := widenRig(t, guardConfig(), nil)
			svc := r.withOwner()
			run, qs := r.threeQuestions(svc)
			for _, name := range order {
				raw := "1"
				if name == scopeQ {
					raw = "2"
				}
				answer(t, svc, "a1", qs[name], raw)
				r.drained()
			}
			if got := r.events("a1", model.EventQuestionAsked); len(got) != 4 {
				t.Errorf("questions asked %q, want the stuck question as the fourth", got)
			}
			if r.workingAgain(run) {
				t.Errorf("run_state events %q, want none back to working", r.events("a1", model.EventRunState))
			}
			if got := r.nudgesNamed(run, prompt.NudgeScopeWidened); got != 0 {
				t.Errorf("scope-widened nudges = %d, want none", got)
			}
		})
	}

	t.Run("SC-19_a_done_pr_between_the_scope_answer_and_the_last_answer_is_not_lost", func(t *testing.T) {
		r, _ := widenRig(t, guardConfig(), nil)
		svc := r.withOwner()
		rep := report.New(r.st, r.clk, slog.New(slog.DiscardHandler))
		run, qs := r.threeQuestions(svc)
		answer(t, svc, "a1", qs[scopeQ], "1")
		r.drained()
		err := rep.Report(t.Context(), run.ID, string(run.Token), donePR)
		if !errors.Is(err, report.ErrResultStands) {
			t.Fatalf("report done_pr while questions are open: %v, want %v", err, report.ErrResultStands)
		}
		r.drained()
		answer(t, svc, "a1", qs[toolQ], "1")
		answer(t, svc, "a1", qs[permQ], "1")
		r.until(r.hasEvent("a1", model.EventGateStarted))
		r.drained()
		if got := r.events("a1", model.EventGateStarted); len(got) != 1 {
			t.Errorf("gate_started %q, want one", got)
		}
		if !r.workingAgain(run) {
			t.Errorf("run_state events %q, want one from reported back to working", r.events("a1", model.EventRunState))
		}
		if got := r.run(run.ID).Result; got == nil || got.Kind != model.ResultDonePR || got.PR != prNumber {
			t.Errorf("run result = %+v, want done_pr #%d", got, prNumber)
		}
		if got := r.nudgesNamed(run, prompt.NudgeScopeWidened); got != 0 {
			t.Errorf("scope-widened nudges = %d, want none: the worker already reported", got)
		}
	})
}

// nudgesNamed counts the run's worker_nudged events of prompt name.
func (r *mergeRig) nudgesNamed(run model.Run, name prompt.Name) int {
	r.t.Helper()
	n := 0
	for _, ev := range r.fullEvents(run.TaskID, model.EventRunState) {
		if ev.RunID == run.ID && ev.Detail == string(name) {
			n++
		}
	}
	return n
}

// see SCENARIOS SC-20
func TestReportedRunLateResultSafetyNet(t *testing.T) {
	parallel(t)
	cases := []struct {
		name     string
		late     model.Result
		forgeErr error
		adopt    bool
	}{
		{name: "SC-20_a_late_done_pr_of_a_driverless_reported_run_is_adopted_and_gated", late: donePR, adopt: true},
		{name: "SC-20_an_adopted_done_pr_whose_pr_cannot_be_read_asks_the_owner_once", late: donePR,
			forgeErr: errors.New("forge: PR read refused")},
		{name: "SC-20_a_late_result_without_a_pr_asks_the_owner_once",
			late: model.Result{Kind: model.ResultNothing, Text: "nothing left"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := widenRig(t, guardConfig(), nil)
			r.withOwner()
			if tc.forgeErr != nil {
				r.f.errs = []error{tc.forgeErr}
			}
			r.start()
			run := r.startScoped("a1", widenBase)
			r.driverless(run, tc.late)
			r.advance(ReconcileEvery)
			if tc.adopt {
				r.until(r.hasEvent("a1", model.EventGateStarted))
				r.drained()
				if !r.workingAgain(run) {
					t.Errorf("run_state events %q, want one back to working", r.events("a1", model.EventRunState))
				}
				if got := r.run(run.ID).Result; got == nil || got.Kind != model.ResultDonePR {
					t.Errorf("run result = %+v, want done_pr", got)
				}
			} else {
				r.until(r.taskIn("a1", model.TaskNeedsOwner))
				r.advance(ReconcileEvery)
				r.drained()
				if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
					t.Errorf("questions asked %q, want exactly one", got)
				}
			}
			if !slices.ContainsFunc(r.events("a1", model.EventReconciled), func(d string) bool {
				return strings.HasPrefix(d, ReconcileLateAdopted) || strings.HasPrefix(d, ReconcileLateAsked)
			}) {
				t.Errorf("reconciled %q, want the late result decided", r.events("a1", model.EventReconciled))
			}
		})
	}
}

// driverless leaves run reported with late as a result sent after the report, on a running task with no
// open question: the state the incident left behind.
func (r *mergeRig) driverless(run model.Run, late model.Result) {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunState(ctx, run.ID, model.RunReported, ""); err != nil {
			return err
		}
		return tx.RecordLateResult(ctx, run.ID, late)
	})
	r.drained()
}

// gatingLate leaves a1 gating with a run that reported blocked and sent late afterwards, and an armed stall timer
// the next pass disarms: the sign that the pass ran.
func (r *mergeRig) gatingLate(late model.Result) model.Run {
	r.t.Helper()
	run := r.startPR("a1", "")
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetRunResult(ctx, run.ID, blockedOutside); err != nil {
			return err
		}
		if err := tx.SetTaskPR(ctx, "a1", prNumber); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, "a1", model.TaskGating, GatingDetail)
	})
	r.until(r.runIn(run.ID, model.RunReported))
	r.tx(func(ctx context.Context, tx *store.Tx) error { return tx.RecordLateResult(ctx, run.ID, late) })
	r.drained()
	r.passMark()
	return r.run(run.ID)
}

// passMark arms a stall timer of a1 that its reported run no longer needs.
func (r *mergeRig) passMark() {
	r.t.Helper()
	r.tx(func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: projAlpha, TaskID: "a1", Kind: TimerStall,
			DueAt: r.clk.Now().Add(100 * ReconcileEvery)})
		return err
	})
}

// reconciledLate counts a1's reconciled events by whether they decided on a late result.
func (r *mergeRig) reconciledLate() (late, other int) {
	r.t.Helper()
	for _, d := range r.events("a1", model.EventReconciled) {
		if isLateReason(d) {
			late++
		} else {
			other++
		}
	}
	return late, other
}

// see SCENARIOS SC-40
func TestGatingTaskLateResult(t *testing.T) {
	parallel(t)
	t.Run("SC-40_a_late_done_pr_of_a_gating_task_is_adopted_once", func(t *testing.T) {
		r := prRig(t, guardConfig())
		r.withOwner()
		r.start()
		run := r.gatingLate(donePR)
		r.advance(ReconcileEvery)
		r.until(func() bool { late, _ := r.reconciledLate(); return late == 1 })
		r.drained()
		if got := r.run(run.ID); got.State != model.RunReported || got.Result == nil ||
			got.Result.Kind != model.ResultDonePR || got.Result.PR != prNumber {
			t.Errorf("run = %s with %+v, want reported with done_pr #%d", got.State, got.Result, prNumber)
		}
		_, before := r.reconciledLate()
		r.passMark()
		r.advance(ReconcileEvery)
		r.until(func() bool { _, other := r.reconciledLate(); return other > before })
		r.drained()
		if late, _ := r.reconciledLate(); late != 1 {
			t.Errorf("late results decided = %d after a second pass, want 1", late)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
	})

	t.Run("SC-40_an_adopted_pr_merges_once_its_gate_is_green", func(t *testing.T) {
		r := prRig(t, guardConfig())
		r.withOwner()
		r.start()
		r.gatingLate(donePR)
		r.advance(ReconcileEvery)
		r.until(func() bool { late, _ := r.reconciledLate(); return late == 1 })
		r.drained()
		r.armGateTimer("a1")
		r.until(r.taskIn("a1", model.TaskDone))
		if diff := cmp.Diff([]string{merged42, hooked42}, r.log.all()); diff != "" {
			t.Errorf("merges (-want +got):\n%s", diff)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 0 {
			t.Errorf("questions asked %q, want none", got)
		}
	})

	t.Run("SC-40_a_late_result_of_another_kind_on_a_gating_task_changes_nothing", func(t *testing.T) {
		r := prRig(t, guardConfig())
		r.withOwner()
		r.start()
		run := r.gatingLate(model.Result{Kind: model.ResultNothing, Text: "nothing left"})
		count := func() int {
			evs, err := r.st.Events(t.Context(), "a1")
			if err != nil {
				t.Fatal(err)
			}
			return len(evs)
		}
		before := count()
		r.advance(ReconcileEvery)
		r.until(func() bool { _, other := r.reconciledLate(); return other == 1 })
		r.drained()
		if got := count(); got != before+1 {
			t.Errorf("events = %d, want %d: only the pass's own stale timer", got, before+1)
		}
		if got := r.run(run.ID).Result; got == nil || got.Kind != model.ResultBlocked {
			t.Errorf("run result = %+v, want blocked", got)
		}
		if got := r.task("a1").State; got != model.TaskGating {
			t.Errorf("a1 = %s, want %s", got, model.TaskGating)
		}
	})

	t.Run("SC-40_a_late_done_pr_of_another_PR_on_a_gating_task_asks_the_owner_once_and_merges_nothing", func(t *testing.T) {
		r := prRig(t, guardConfig())
		r.withOwner()
		r.start()
		run := r.gatingLate(model.Result{Kind: model.ResultDonePR, PR: prSecond})
		r.advance(ReconcileEvery)
		r.until(func() bool { late, _ := r.reconciledLate(); return late == 1 })
		r.quiet()
		r.noBackground()
		if got := r.lastDetail("a1"); !strings.HasPrefix(got, ReconcileLateAsked) || !strings.Contains(got, "#43") ||
			!strings.Contains(got, "#42") {
			t.Errorf("task detail = %q, want the question to name #43 and the task's own #42", got)
		}
		r.advance(ReconcileEvery)
		r.quiet()
		r.noBackground()
		if got := r.task("a1"); got.State != model.TaskNeedsOwner || got.PR != prNumber {
			t.Errorf("a1 = %s with #%d, want %s with #%d", got.State, got.PR, model.TaskNeedsOwner, prNumber)
		}
		if got := r.run(run.ID).Result; got == nil || got.Kind != model.ResultBlocked {
			t.Errorf("run result = %+v, want blocked", got)
		}
		if got := r.events("a1", model.EventQuestionAsked); len(got) != 1 {
			t.Errorf("questions asked %q, want one", got)
		}
		if got := r.log.all(); len(got) != 0 {
			t.Errorf("merges = %v, want none", got)
		}
	})

	t.Run("SC-40_a_store_error_while_adopting_is_returned_and_leaves_the_result", func(t *testing.T) {
		r := prRig(t, guardConfig())
		r.start()
		run := r.gatingLate(donePR)
		task, runs := r.task("a1"), r.runs("a1")
		r.sqlOnLoop(`CREATE TRIGGER fault_adopt BEFORE INSERT ON events WHEN NEW.detail LIKE '` + ReconcileLateAdopted + `%'
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`)
		var err error
		r.onLoop(func(ctx context.Context) {
			_, err = r.s.adoptReportedLate(ctx, r.alpha(), task, runs, false)
		})
		if err == nil || !strings.Contains(err.Error(), "injected fault") {
			t.Errorf("adoptReportedLate = %v, want the store's error", err)
		}
		got := r.run(run.ID)
		if got.State != model.RunReported || got.Result == nil || got.Result.Kind != model.ResultBlocked {
			t.Errorf("run = %s with %+v, want reported with blocked", got.State, got.Result)
		}
	})
}

// lateStepRig is a PR rig whose gating task a1 has a late done_pr no pass has decided on.
func lateStepRig(t *testing.T) (*mergeRig, func() model.Run) {
	r := prRig(t, guardConfig())
	return r, func() model.Run { return r.gatingLate(donePR) }
}

// see SCENARIOS SC-40
func TestGatingTaskLateResultFaults(t *testing.T) {
	parallel(t)
	t.Run("SC-40_each_unreadable_or_unwritable_store_call_of_the_question_about_another_PR_fails_the_pass", func(t *testing.T) {
		n := stepSweep(t, func(t *testing.T) (*mergeRig, func() model.Run) {
			r := prRig(t, guardConfig())
			return r, func() model.Run { return r.gatingLate(model.Result{Kind: model.ResultDonePR, PR: prSecond}) }
		}, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.reconcileGaps(ctx, r.alpha(), a.task, a.runs, nil, false, false)
		})
		if n < 4 {
			t.Errorf("store calls = %d, want the lease and event reads, the move and its record", n)
		}
	})
	t.Run("SC-40_each_unreadable_or_unwritable_store_call_of_the_adoption_fails_the_pass", func(t *testing.T) {
		n := stepSweep(t, lateStepRig, func(r *mergeRig, ctx context.Context, a swept) error {
			return r.s.reconcileGaps(ctx, r.alpha(), a.task, a.runs, nil, false, false)
		})
		if n < 3 {
			t.Errorf("store calls = %d, want the two event reads and the adoption", n)
		}
	})
}
