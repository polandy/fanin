package report

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

const missedItem = "Two policies or one?"

// fakeDescriptions records the PRs it was asked about and answers missing and err.
type fakeDescriptions struct {
	missing []string
	head    string
	err     error
	calls   []int
	// entered, when set, is signalled and the call then waits for its context to end.
	entered chan struct{}
}

func (f *fakeDescriptions) Missing(ctx context.Context, _ model.Run, pr int) (model.DescriptionRead, error) {
	f.calls = append(f.calls, pr)
	if f.entered != nil {
		f.entered <- struct{}{}
		<-ctx.Done()
		return model.DescriptionRead{}, ctx.Err()
	}
	return model.DescriptionRead{Head: f.head, Missing: f.missing}, f.err
}

func donePR() model.Result { return model.Result{Kind: model.ResultDonePR, PR: 42} }

// checked is newEnv with f as the description check.
func checked(t *testing.T, f *fakeDescriptions) *env {
	t.Helper()
	e := newEnv(t)
	e.svc.CheckDescriptions(f)
	return e
}

func (e *env) report(res model.Result) error {
	return e.svc.Report(context.Background(), "r2", curToken, res)
}

// wantAccepted asserts that r2 holds a done_pr result.
func (e *env) wantAccepted(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("Report: %v, want accepted", err)
	}
	run, err := e.st.Run(context.Background(), "r2")
	if err != nil || run.Result == nil || run.Result.Kind != model.ResultDonePR {
		t.Fatalf("run = %+v, %v; want a done_pr result", run, err)
	}
}

// wantRefused asserts that the report was refused and nothing but the refusal was recorded.
func (e *env) wantRefused(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrDescription) {
		t.Fatalf("err = %v, want ErrDescription", err)
	}
	if got := e.events(t, model.EventResultReported); len(got) != 0 {
		t.Errorf("result_reported = %+v, want none", got)
	}
	run, err := e.st.Run(context.Background(), "r2")
	if err != nil || run.Result != nil || run.State != model.RunWorking {
		t.Errorf("run = %+v, %v; want working with no result", run, err)
	}
}

// TestReportDescriptionAW66 covers SCENARIOS AW-66: a done_pr whose description misses decisions is refused once.
func TestReportDescriptionAW66(t *testing.T) {
	t.Run("AW-66_a_missing_decision_is_refused_with_its_text", func(t *testing.T) {
		f := &fakeDescriptions{missing: []string{missedItem, "Kept the name"}}
		e := checked(t, f)
		err := e.report(donePR())
		e.wantRefused(t, err)
		msg := err.Error()
		for _, want := range f.missing {
			if !strings.Contains(msg, want) {
				t.Errorf("message = %q, want %q in it", msg, want)
			}
		}
		if want := "edit the PR description with gh pr edit, or call fanin_push with your branch and the " +
			"whole new body, then report done_pr again"; !strings.HasSuffix(msg, want) {
			t.Errorf("message = %q, want it to end with %q", msg, want)
		}
		if len(f.calls) != 1 || f.calls[0] != 42 {
			t.Errorf("calls = %v, want PR 42", f.calls)
		}
	})
	t.Run("AW-66_the_same_head_reports_again_and_is_accepted", func(t *testing.T) {
		f := &fakeDescriptions{missing: []string{missedItem}, head: "h1"}
		e := checked(t, f)
		e.wantRefused(t, e.report(donePR()))
		e.wantAccepted(t, e.report(donePR()))
		if len(f.calls) != 2 {
			t.Errorf("calls = %v, want a read per done_pr", f.calls)
		}
	})
	t.Run("AW-66_a_new_head_is_refused_again", func(t *testing.T) {
		f := &fakeDescriptions{missing: []string{missedItem}, head: "h1"}
		e := checked(t, f)
		e.wantRefused(t, e.report(donePR()))
		e.wantAccepted(t, e.report(donePR()))
		f.head = "h2"
		if err := e.report(donePR()); !errors.Is(err, ErrDescription) {
			t.Errorf("err = %v, want ErrDescription for the new head", err)
		}
		f.missing = nil
		if err := e.report(donePR()); !errors.Is(err, ErrUnchanged) {
			t.Errorf("err = %v, want ErrUnchanged once nothing is missing", err)
		}
	})
	t.Run("AW-66_the_refusal_survives_a_restart", func(t *testing.T) {
		f := &fakeDescriptions{missing: []string{missedItem}, head: "h1"}
		e := checked(t, f)
		e.wantRefused(t, e.report(donePR()))
		e.svc = New(e.st, e.clk, slog.New(slog.DiscardHandler))
		e.svc.CheckDescriptions(f)
		e.wantAccepted(t, e.report(donePR()))
	})
	t.Run("AW-66_a_complete_description_is_accepted_at_once", func(t *testing.T) {
		f := &fakeDescriptions{}
		e := checked(t, f)
		e.wantAccepted(t, e.report(donePR()))
		if len(f.calls) != 1 {
			t.Errorf("calls = %v, want one", f.calls)
		}
	})
	t.Run("AW-66_a_failed_forge_read_accepts_and_warns", func(t *testing.T) {
		e := checked(t, &fakeDescriptions{err: errors.New("forge: rate limited")})
		e.wantAccepted(t, e.report(donePR()))
		if log := e.log.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "rate limited") {
			t.Errorf("log = %q, want a warning with the cause", log)
		}
	})
	t.Run("AW-66_a_forge_read_over_the_timeout_accepts_and_warns", func(t *testing.T) {
		f := &fakeDescriptions{entered: make(chan struct{})}
		e := checked(t, f)
		done := make(chan error, 1)
		go func() { done <- e.report(donePR()) }()
		<-f.entered
		e.clk.Advance(DescriptionTimeout)
		e.wantAccepted(t, <-done)
		if log := e.log.String(); !strings.Contains(log, errDescriptionSlow.Error()) {
			t.Errorf("log = %q, want the timeout", log)
		}
	})
	t.Run("AW-66_a_refusal_the_write_budget_drops_is_not_made", func(t *testing.T) {
		e := checked(t, &fakeDescriptions{missing: []string{missedItem}})
		err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for i := range model.ObservationEventLimit {
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventProgress, Project: project, TaskID: "t1",
					RunID: "r2", Detail: "beat " + strconv.Itoa(i)}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("fill the budget: %v", err)
		}
		e.wantAccepted(t, e.report(donePR()))
	})
}

// TestReportDescriptionNotCheckedAW66 covers SCENARIOS AW-66: only a done_pr of the current run is checked.
func TestReportDescriptionNotCheckedAW66(t *testing.T) {
	for _, res := range []model.Result{
		{Kind: model.ResultPushed, Branch: branchX},
		{Kind: model.ResultCommitted, Branch: branchX},
		{Kind: model.ResultIssue, Issue: 3},
		{Kind: model.ResultNothing, Text: "x"},
		{Kind: model.ResultBlocked, Reason: model.ReasonEnvBroken, Text: "x"},
	} {
		t.Run("AW-66_no_check_for_"+string(res.Kind), func(t *testing.T) {
			f := &fakeDescriptions{missing: []string{missedItem}}
			e := newEnvTask(t, model.Task{ID: "t1", Project: project, Title: "build", Shape: model.ShapePR, PR: 42})
			e.svc.CheckDescriptions(f)
			if err := e.report(res); err != nil {
				t.Fatalf("Report: %v", err)
			}
			run, err := e.st.Run(context.Background(), "r2")
			if err != nil || run.Result == nil || len(f.calls) != 0 {
				t.Errorf("result = %+v, %v, calls = %v; want a result and no check", run.Result, err, f.calls)
			}
		})
	}
	t.Run("AW-66_a_run_that_holds_a_result_is_checked_for_a_decision_recorded_later", func(t *testing.T) {
		f := &fakeDescriptions{head: "h1"}
		e := checked(t, f)
		e.wantAccepted(t, e.report(donePR()))
		f.missing = []string{missedItem}
		if err := e.report(donePR()); !errors.Is(err, ErrDescription) {
			t.Errorf("err = %v, want ErrDescription", err)
		}
		if err := e.report(donePR()); !errors.Is(err, ErrUnchanged) {
			t.Errorf("err = %v, want ErrUnchanged on the same head", err)
		}
	})
	t.Run("AW-66_no_check_for_a_stale_run_or_a_wrong_token", func(t *testing.T) {
		f := &fakeDescriptions{missing: []string{missedItem}}
		e := checked(t, f)
		ctx := context.Background()
		if err := e.svc.Report(ctx, "r2", wrongTok, donePR()); !errors.Is(err, ErrToken) {
			t.Errorf("wrong token: %v, want ErrToken", err)
		}
		if err := e.svc.Report(ctx, "r9", curToken, donePR()); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("unknown run: %v, want ErrNotFound", err)
		}
		// r1 rolled over: its report is a late result.
		if err := e.svc.Report(ctx, "r1", oldToken, donePR()); err != nil {
			t.Errorf("stale run: %v", err)
		}
		if len(e.events(t, model.EventLateResult)) != 1 || len(f.calls) != 0 {
			t.Errorf("late = %+v, calls = %v; want one late result and no check", e.events(t, model.EventLateResult), f.calls)
		}
	})
}

// TestBoundAW66 covers SCENARIOS AW-66, AW-73 and AW-74: a bound read ends after DescriptionTimeout.
func TestBoundAW66(t *testing.T) {
	t.Run("AW-73_a_read_over_the_timeout_ends_with_the_timeout", func(t *testing.T) {
		f := &fakeDescriptions{entered: make(chan struct{})}
		e := newEnv(t)
		check := Bound(f, e.clk)
		done := make(chan error, 1)
		go func() { _, err := check.Missing(context.Background(), model.Run{}, 42); done <- err }()
		<-f.entered
		e.clk.Advance(DescriptionTimeout)
		if err := <-done; !errors.Is(err, errDescriptionSlow) {
			t.Errorf("err = %v, want the timeout", err)
		}
	})
	t.Run("AW-73_a_read_in_time_answers", func(t *testing.T) {
		f := &fakeDescriptions{missing: []string{missedItem}, head: "h1"}
		got, err := Bound(f, newEnv(t).clk).Missing(context.Background(), model.Run{}, 42)
		if err != nil || got.Head != "h1" || len(got.Missing) != 1 {
			t.Errorf("Missing = %+v, %v; want h1 and one item", got, err)
		}
	})
}
