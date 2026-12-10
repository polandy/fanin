package report

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// hold reports first on r2 and puts the task into gating, so the result is held by the scheduler.
func (e *env) hold(t *testing.T, first model.Result) {
	t.Helper()
	ctx := context.Background()
	if err := e.svc.Report(ctx, "r2", curToken, first); err != nil {
		t.Fatalf("first Report = %v", err)
	}
	err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetRunState(ctx, "r2", model.RunReported, "")
	})
	if err != nil {
		t.Fatalf("hold: %v", err)
	}
}

func (e *env) eventCount(t *testing.T) int {
	t.Helper()
	evs, err := e.st.Events(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	return len(evs)
}

// TestUnchangedReport covers SCENARIOS WD-18 to WD-21: an identical repeated report is unchanged and records nothing.
func TestUnchangedReport(t *testing.T) {
	ctx := context.Background()
	donePR := model.Result{Kind: model.ResultDonePR, PR: 42}
	t.Run("WD-18_the_same_result_twice_is_unchanged_and_writes_no_event", func(t *testing.T) {
		e := newEnv(t)
		e.hold(t, donePR)
		before := e.eventCount(t)
		for range 3 {
			if err := e.svc.Report(ctx, "r2", curToken, donePR); !errors.Is(err, ErrUnchanged) {
				t.Fatalf("repeated Report = %v, want ErrUnchanged", err)
			}
		}
		if got := e.eventCount(t); got != before {
			t.Errorf("events = %d, want %d: a repeat writes none", got, before)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 0 {
			t.Errorf("late_result events = %v, want none", got)
		}
		if got := e.events(t, model.EventResultReported); len(got) != 1 {
			t.Errorf("result_reported events = %d, want 1", len(got))
		}
	})
	t.Run("WD-18_a_result_that_differs_only_in_whitespace_is_identical", func(t *testing.T) {
		e := newEnv(t)
		e.hold(t, model.Result{Kind: model.ResultNothing, Text: "all done"})
		before := e.eventCount(t)
		again := model.Result{Kind: model.ResultNothing, Text: "  all \t done \n"}
		if err := e.svc.Report(ctx, "r2", curToken, again); !errors.Is(err, ErrUnchanged) {
			t.Fatalf("Report = %v, want ErrUnchanged", err)
		}
		if got := e.eventCount(t); got != before {
			t.Errorf("events = %d, want %d", got, before)
		}
	})
	t.Run("WD-18_a_live_run_sent_back_to_work_reports_the_same_result_again", func(t *testing.T) {
		e := newEnv(t)
		pushed := model.Result{Kind: model.ResultPushed, Branch: "feat/x"}
		if err := e.svc.Report(ctx, "r2", curToken, pushed); err != nil {
			t.Fatalf("first Report = %v", err)
		}
		if err := e.svc.Report(ctx, "r2", curToken, pushed); err != nil {
			t.Fatalf("second Report = %v, want it taken as a fresh report of a working run", err)
		}
	})
	t.Run("WD-19_a_different_result_is_handled_as_before", func(t *testing.T) {
		e := newEnv(t)
		e.hold(t, donePR)
		other := model.Result{Kind: model.ResultNothing, Text: "nothing to do"}
		err := e.svc.Report(ctx, "r2", curToken, other)
		if !errors.Is(err, ErrResultStands) {
			t.Fatalf("Report = %v, want ErrResultStands", err)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 || got[0].Detail != string(model.ResultNothing) {
			t.Errorf("late_result events = %v, want one of nothing", got)
		}
	})
	t.Run("WD-20_a_second_late_result_of_the_same_kind_writes_nothing", func(t *testing.T) {
		e := newEnv(t)
		e.hold(t, donePR)
		blocked := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which socket?"}
		if err := e.svc.Report(ctx, "r2", curToken, blocked); !errors.Is(err, ErrResultStands) {
			t.Fatalf("second Report = %v, want ErrResultStands", err)
		}
		before := e.eventCount(t)
		blocked.Text = "which port, really?"
		if err := e.svc.Report(ctx, "r2", curToken, blocked); !errors.Is(err, ErrUnchanged) {
			t.Fatalf("third Report = %v, want ErrUnchanged", err)
		}
		if got := e.eventCount(t); got != before {
			t.Errorf("events = %d, want %d", got, before)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 {
			t.Errorf("late_result events = %d, want 1", len(got))
		}
	})
	t.Run("WD-20_a_handed_over_run_keeps_one_late_result_per_kind", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(ctx, "r1", oldToken, donePR); err != nil {
			t.Fatalf("first late Report = %v", err)
		}
		next := model.Result{Kind: model.ResultDonePR, PR: 43}
		if err := e.svc.Report(ctx, "r1", oldToken, next); !errors.Is(err, ErrUnchanged) {
			t.Fatalf("second late Report = %v, want ErrUnchanged", err)
		}
		if err := e.svc.Report(ctx, "r1", oldToken, donePR); !errors.Is(err, ErrUnchanged) {
			t.Fatalf("repeated late Report = %v, want ErrUnchanged", err)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 {
			t.Errorf("late_result events = %d, want 1", len(got))
		}
		if got := e.result(t, "r1"); got == nil || got.PR != 42 {
			t.Errorf("result of r1 = %+v, want the first late result kept", got)
		}
	})
	t.Run("WD-21_a_store_error_while_checking_is_an_error_never_unchanged", func(t *testing.T) {
		e := newEnv(t)
		e.hold(t, donePR)
		if err := e.st.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		err := e.svc.Report(ctx, "r2", curToken, donePR)
		if err == nil || errors.Is(err, ErrUnchanged) {
			t.Fatalf("Report = %v, want a store error", err)
		}
		if strings.Contains(err.Error(), "unchanged") {
			t.Errorf("error %q reads like unchanged", err)
		}
	})
}

// TestDonePROnce covers SCENARIOS AW-54 and AW-55: done_pr is a one-time report.
func TestDonePROnce(t *testing.T) {
	ctx := context.Background()
	donePR := model.Result{Kind: model.ResultDonePR, PR: 42}
	t.Run("AW-54_the_same_PR_again_from_a_working_run_is_unchanged_and_writes_no_event", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(ctx, "r2", curToken, donePR); err != nil {
			t.Fatalf("first Report = %v", err)
		}
		before := e.eventCount(t)
		again := donePR
		again.Text = "a-1: done in abc123"
		if err := e.svc.Report(ctx, "r2", curToken, again); !errors.Is(err, ErrUnchanged) {
			t.Fatalf("repeated Report = %v, want ErrUnchanged", err)
		}
		if got := e.eventCount(t); got != before {
			t.Errorf("events = %d, want %d: a repeat writes none", got, before)
		}
		if got := e.events(t, model.EventResultReported); len(got) != 1 {
			t.Errorf("result_reported events = %d, want 1", len(got))
		}
	})
	t.Run("AW-55_another_PR_from_a_working_run_is_handled_as_before", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(ctx, "r2", curToken, donePR); err != nil {
			t.Fatalf("first Report = %v", err)
		}
		other := model.Result{Kind: model.ResultDonePR, PR: 43}
		if err := e.svc.Report(ctx, "r2", curToken, other); err != nil {
			t.Fatalf("Report of another PR = %v, want it recorded", err)
		}
		if got := e.events(t, model.EventResultReported); len(got) != 2 {
			t.Errorf("result_reported events = %d, want 2", len(got))
		}
	})
}
