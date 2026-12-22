package sched

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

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
