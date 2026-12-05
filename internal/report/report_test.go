package report

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	oldToken  = "token-of-run-1"
	curToken  = "token-of-run-2"
	project   = "alpha"
	branchX   = "feat/x"
	textStuck = "stuck"
	wrongTok  = "wrong run token"
)

var t0 = time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)

type env struct {
	st  *store.Store
	clk *clock.Manual
	svc *Service
	log *bytes.Buffer
}

// newEnv stores task t1 with the rolled-over run r1 and the working run r2.
func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvTask(t, model.Task{ID: "t1", Project: project, Title: "build", Shape: model.ShapePR})
}

// newEnvTask is newEnv with task as t1.
func newEnvTask(t *testing.T, task model.Task) *env {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewManual(t0)
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	err = st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, task); err != nil {
			return err
		}
		if err := tx.CreateRun(ctx, model.Run{ID: "r1", TaskID: "t1", Number: 1, Token: oldToken,
			State: model.RunRolledOver}); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: "r2", TaskID: "t1", Number: 2, Token: curToken,
			State: model.RunWorking})
	})
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	var buf bytes.Buffer
	return &env{st: st, clk: clk, svc: New(st, clk, slog.New(slog.NewTextHandler(&buf, nil))), log: &buf}
}

func (e *env) events(t *testing.T, typ model.EventType) []model.Event {
	t.Helper()
	evs, err := e.st.Events(context.Background(), "t1")
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

func (e *env) result(t *testing.T, id model.RunID) *model.Result {
	t.Helper()
	r, err := e.st.Run(context.Background(), id)
	if err != nil {
		t.Fatalf("Run(%s): %v", id, err)
	}
	return r.Result
}

func TestReportToken(t *testing.T) {
	blocked := model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which port?"}
	cases := []struct {
		name  string
		run   model.RunID
		token string
		want  error
		log   string
	}{
		{"WD-10_handed_over_run_with_a_wrong_token_is_refused", "r1", "forged", ErrToken, wrongTok},
		{"AW-1_older_run_token_on_the_current_run_is_refused", "r2", oldToken, ErrToken, wrongTok},
		{"AW-1_empty_token_is_refused", "r2", "", ErrToken, wrongTok},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			err := e.svc.Report(context.Background(), tc.run, tc.token, blocked)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Report = %v, want %v", err, tc.want)
			}
			logged := e.log.String()
			if !strings.Contains(logged, tc.log) || !strings.Contains(logged, "run_id="+string(tc.run)) ||
				!strings.Contains(logged, "task_id=t1") || !strings.Contains(logged, "project="+project) {
				t.Errorf("log = %q, want a line %q with task_id, run_id and project", logged, tc.log)
			}
			if strings.Contains(logged, oldToken) || strings.Contains(logged, curToken) {
				t.Errorf("log carries a token: %q", logged)
			}
			if got := e.events(t, model.EventResultReported); len(got) != 0 {
				t.Errorf("result_reported events = %v, want none", got)
			}
			if r := e.result(t, tc.run); r != nil {
				t.Errorf("result of %s = %+v, want none", tc.run, r)
			}
		})
	}
	t.Run("AW-1_current_run_with_its_token_is_taken", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(context.Background(), "r2", curToken, blocked); err != nil {
			t.Fatalf("Report: %v", err)
		}
		if diff := cmp.Diff(&blocked, e.result(t, "r2")); diff != "" {
			t.Errorf("result (-want +got):\n%s", diff)
		}
		if got := e.events(t, model.EventResultReported); len(got) != 1 || got[0].RunID != "r2" {
			t.Errorf("result_reported events = %v, want one of r2", got)
		}
		if e.log.Len() != 0 {
			t.Errorf("log = %q, want nothing for an accepted report", e.log.String())
		}
	})
}

// TestLateReport covers SCENARIOS WD-10: a run fanind timed out or handed over keeps a late result.
func TestLateReport(t *testing.T) {
	ctx := context.Background()
	late := model.Result{Kind: model.ResultDonePR, PR: 42}
	t.Run("a_handed_over_run_stores_its_late_result", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(ctx, "r1", oldToken, late); err != nil {
			t.Fatalf("Report = %v, want the late result kept", err)
		}
		if diff := cmp.Diff(&late, e.result(t, "r1")); diff != "" {
			t.Errorf("result of r1 (-want +got):\n%s", diff)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 || got[0].RunID != "r1" ||
			got[0].Detail != string(model.ResultDonePR) {
			t.Errorf("late_result events = %v, want one of r1", got)
		}
		if got := e.events(t, model.EventResultReported); len(got) != 0 {
			t.Errorf("result_reported events = %v, want none: a late result is no current report", got)
		}
		if r := e.result(t, "r2"); r != nil {
			t.Errorf("result of r2 = %+v, want none", r)
		}
	})
	t.Run("a_timed_out_run_stores_its_late_result", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunState(ctx, "r2", model.RunTimedOut, "timeout")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Report(ctx, "r2", curToken, late); err != nil {
			t.Fatalf("Report = %v, want the late result kept", err)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 || got[0].RunID != "r2" {
			t.Errorf("late_result events = %v, want one of r2", got)
		}
	})
	t.Run("an_invalid_late_result_is_refused", func(t *testing.T) {
		e := newEnv(t)
		err := e.svc.Report(ctx, "r1", oldToken, model.Result{Kind: model.ResultDonePR})
		if !errors.Is(err, model.ErrInvalidResult) {
			t.Fatalf("Report = %v, want ErrInvalidResult", err)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 0 {
			t.Errorf("late_result events = %v, want none", got)
		}
	})
}

func TestReportEndedCurrentRunIsStale(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetRunState(ctx, "r2", model.RunFailed, "gone")
	}); err != nil {
		t.Fatal(err)
	}
	err := e.svc.Report(ctx, "r2", curToken, model.Result{Kind: model.ResultNothing, Text: "late"})
	if !errors.Is(err, ErrStaleRun) {
		t.Fatalf("Report = %v, want ErrStaleRun", err)
	}
	if got := e.events(t, model.EventResultReported); len(got) != 0 {
		t.Errorf("result_reported events = %v, want none", got)
	}
}

func TestReportUnknownRun(t *testing.T) {
	e := newEnv(t)
	err := e.svc.Report(context.Background(), "nope", curToken, model.Result{Kind: model.ResultNothing, Text: "x"})
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Report = %v, want store.ErrNotFound", err)
	}
}

func TestReportBlockedTextIsCapped(t *testing.T) {
	t.Run("AW-2_long_blocked_text_is_one_line_of_400", func(t *testing.T) {
		e := newEnv(t)
		long := "which\nport\tshall " + strings.Repeat("x", 1000)
		if err := e.svc.Report(context.Background(), "r2", curToken,
			model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: long}); err != nil {
			t.Fatalf("Report: %v", err)
		}
		got := e.result(t, "r2").Text
		if n := len([]rune(got)); n != model.FieldCap || strings.ContainsAny(got, "\n\t") ||
			!strings.HasPrefix(got, "which port shall x") {
			t.Errorf("text = %q (%d chars), want one line of %d", got, n, model.FieldCap)
		}
	})
}

func TestReportPRNumber(t *testing.T) {
	t.Run("GH-14_done_pr_without_number_is_refused", func(t *testing.T) {
		e := newEnv(t)
		err := e.svc.Report(context.Background(), "r2", curToken, model.Result{Kind: model.ResultDonePR})
		if !errors.Is(err, model.ErrInvalidResult) {
			t.Fatalf("Report = %v, want ErrInvalidResult", err)
		}
		if r := e.result(t, "r2"); r != nil {
			t.Errorf("result = %+v, want none", r)
		}
	})
	t.Run("GH-14_done_pr_carries_its_number", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(context.Background(), "r2", curToken,
			model.Result{Kind: model.ResultDonePR, PR: 42}); err != nil {
			t.Fatalf("Report: %v", err)
		}
		if got := e.result(t, "r2"); got.PR != 42 {
			t.Errorf("PR = %d, want 42", got.PR)
		}
	})
}

func TestReportPushedWithKnownPR(t *testing.T) {
	pushed := model.Result{Kind: model.ResultPushed, Branch: branchX, Text: "review fixed"}
	cases := []struct {
		name  string
		task  model.Task
		setup func(t *testing.T, e *env)
		want  model.Result
	}{
		{name: "GH-18_pushed_after_the_runs_done_pr_is_done_pr_for_that_PR",
			setup: func(t *testing.T, e *env) {
				if err := e.svc.Report(context.Background(), "r2", curToken,
					model.Result{Kind: model.ResultDonePR, PR: 42, Branch: branchX}); err != nil {
					t.Fatalf("Report done_pr: %v", err)
				}
			},
			want: model.Result{Kind: model.ResultDonePR, PR: 42, Branch: branchX, Text: pushed.Text}},
		{name: "GH-18_pushed_on_a_task_that_names_its_PR_is_done_pr_for_it",
			task: model.Task{ID: "t1", Project: project, Title: "continue", Shape: model.ShapePR, Branch: branchX,
				PR: 7},
			setup: func(*testing.T, *env) {},
			want:  model.Result{Kind: model.ResultDonePR, PR: 7, Branch: branchX, Text: pushed.Text}},
		{name: "GH-18_pushed_without_a_known_PR_stays_pushed",
			setup: func(*testing.T, *env) {}, want: pushed},
		{name: "GH-18_pushed_on_an_analysis_task_that_names_a_PR_stays_pushed",
			task:  model.Task{ID: "t1", Project: project, Title: "look", Shape: model.ShapeAnalysis, PR: 7},
			setup: func(*testing.T, *env) {}, want: pushed},
		{name: "GH-18_pushed_after_another_kind_stays_pushed",
			setup: func(t *testing.T, e *env) {
				if err := e.svc.Report(context.Background(), "r2", curToken,
					model.Result{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: textStuck}); err != nil {
					t.Fatalf("Report blocked: %v", err)
				}
			},
			want: pushed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.task.ID != "" {
				e = newEnvTask(t, tc.task)
			}
			tc.setup(t, e)
			if err := e.svc.Report(context.Background(), "r2", curToken, pushed); err != nil {
				t.Fatalf("Report pushed: %v", err)
			}
			if diff := cmp.Diff(&tc.want, e.result(t, "r2")); diff != "" {
				t.Errorf("result (-want +got):\n%s", diff)
			}
			evs := e.events(t, model.EventResultReported)
			if got := evs[len(evs)-1].Detail; got != string(tc.want.Kind) {
				t.Errorf("result_reported = %q, want %q", got, tc.want.Kind)
			}
		})
	}
}

func TestReportAnalysisKinds(t *testing.T) {
	t.Run("FP-3_issue_nothing_and_blocked_arrive_as_own_events", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		reports := []model.Result{
			{Kind: model.ResultIssue, Issue: 7, IssueURL: "https://forge.example/o/r/issues/7"},
			{Kind: model.ResultNothing, Text: "no open task"},
			{Kind: model.ResultBlocked, Reason: model.ReasonNeedsDecision, Text: "which port?"},
		}
		for _, r := range reports {
			if err := e.svc.Report(ctx, "r2", curToken, r); err != nil {
				t.Fatalf("Report(%s): %v", r.Kind, err)
			}
		}
		var got []string
		for _, ev := range e.events(t, model.EventResultReported) {
			got = append(got, ev.Detail)
		}
		want := []string{string(model.ResultIssue), string(model.ResultNothing), string(model.ResultBlocked)}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("result_reported details (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(&reports[2], e.result(t, "r2")); diff != "" {
			t.Errorf("newest result (-want +got):\n%s", diff)
		}
	})
}

func TestProgress(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if err := e.svc.Progress(ctx, "r2", curToken, "running\ntests "+strings.Repeat("y", 500)); err != nil {
		t.Fatalf("Progress: %v", err)
	}
	if err := e.svc.Progress(ctx, "r2", curToken, " "); err != nil {
		t.Fatalf("Progress: %v", err)
	}
	if err := e.svc.Progress(ctx, "r1", oldToken, "old"); !errors.Is(err, ErrStaleRun) {
		t.Fatalf("Progress of r1 = %v, want ErrStaleRun", err)
	}
	if err := e.svc.Progress(ctx, "r2", oldToken, "old"); !errors.Is(err, ErrToken) {
		t.Fatalf("Progress with r1's token = %v, want ErrToken", err)
	}
	evs := e.events(t, model.EventProgress)
	if len(evs) != 2 {
		t.Fatalf("progress events = %v, want 2", evs)
	}
	if d := evs[0].Detail; len([]rune(d)) != model.FieldCap || !strings.HasPrefix(d, "running tests y") {
		t.Errorf("detail = %q, want one line of %d", d, model.FieldCap)
	}
	if evs[1].Detail != heartbeatDetail || evs[1].RunID != "r2" {
		t.Errorf("second event = %+v, want a heartbeat of r2", evs[1])
	}
}

func TestFromWire(t *testing.T) {
	got, err := FromWire(faninmcp.Report{Kind: faninmcp.KindIssue, Issue: 3, IssueURL: "https://x/3", Text: "n"})
	if err != nil {
		t.Fatal(err)
	}
	want := model.Result{Kind: model.ResultIssue, Issue: 3, IssueURL: "https://x/3", Text: "n"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("FromWire (-want +got):\n%s", diff)
	}
	if _, err := FromWire(faninmcp.Report{Kind: "finished"}); !errors.Is(err, model.ErrUnknownValue) {
		t.Errorf("FromWire(finished) = %v, want ErrUnknownValue", err)
	}
}

// TestKindsMatchModel keeps the public contract and the model in step.
func TestKindsMatchModel(t *testing.T) {
	var got []string
	for _, k := range faninmcp.Kinds {
		got = append(got, string(k))
	}
	var want []string
	for _, k := range model.AllResultKinds {
		want = append(want, string(k))
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("faninmcp.Kinds differ from model.AllResultKinds (-want +got):\n%s", diff)
	}
	if faninmcp.TextCap != model.FieldCap {
		t.Errorf("faninmcp.TextCap = %d, want model.FieldCap %d", faninmcp.TextCap, model.FieldCap)
	}
}

func (e *env) budget(t *testing.T, id model.RunID) model.Budget {
	t.Helper()
	r, err := e.st.Run(context.Background(), id)
	if err != nil {
		t.Fatalf("Run(%s): %v", id, err)
	}
	return r.Budget
}

func TestUsage(t *testing.T) {
	ctx := context.Background()
	first := model.Usage{InputTokens: 1000, OutputTokens: 100, ContextPct: 5}
	t.Run("AW-14_each_new_response_adds_to_the_run_total", func(t *testing.T) {
		e := newEnv(t)
		for _, u := range []model.Usage{first, first, {InputTokens: 3000, OutputTokens: 200, ContextPct: 15}} {
			if err := e.svc.Usage(ctx, "r2", curToken, u); err != nil {
				t.Fatalf("Usage(%+v): %v", u, err)
			}
		}
		// AW-38: the second context reads its first 1000 tokens from the cache.
		want := model.Budget{InputTokens: 4000, OutputTokens: 300, TotalTokens: 4300, BillableTokens: 4600,
			ContextPct: 15, SeenInput: 3000, SeenOutput: 200}
		if d := cmp.Diff(want, e.budget(t, "r2")); d != "" {
			t.Errorf("budget (-want +got):\n%s", d)
		}
		if got := e.events(t, model.EventTokenUsage); len(got) != 0 {
			t.Errorf("token_usage events = %v, want none; the total is on the run (UI-R09)", got)
		}
	})
	t.Run("AW-14_usage_keeps_the_ladder_counts", func(t *testing.T) {
		e := newEnv(t)
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetRunCounts(ctx, "r2", model.Budget{FixRounds: 2, Stalls: 1})
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Usage(ctx, "r2", curToken, first); err != nil {
			t.Fatal(err)
		}
		if b := e.budget(t, "r2"); b.FixRounds != 2 || b.Stalls != 1 || b.TotalTokens != 1100 {
			t.Errorf("budget = %+v, want fix rounds 2, stalls 1 and 1100 tokens", b)
		}
	})
	cases := []struct {
		name  string
		run   model.RunID
		token string
		u     model.Usage
		want  error
	}{
		{"AW-14_older_run_is_refused", "r1", oldToken, first, ErrStaleRun},
		{"AW-14_wrong_token_is_refused", "r2", oldToken, first, ErrToken},
		{"AW-14_share_over_100_is_refused", "r2", curToken, model.Usage{ContextPct: 101}, model.ErrInvalidUsage},
		{"unknown_run", "nope", curToken, first, store.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if err := e.svc.Usage(ctx, tc.run, tc.token, tc.u); !errors.Is(err, tc.want) {
				t.Fatalf("Usage = %v, want %v", err, tc.want)
			}
			if got := e.events(t, model.EventTokenUsage); len(got) != 0 {
				t.Errorf("token_usage events = %v, want none", got)
			}
			if b := e.budget(t, "r2"); b != (model.Budget{}) {
				t.Errorf("budget of r2 = %+v, want it untouched", b)
			}
		})
	}
}

// TestCurrent covers SCENARIOS AW-20: fanin_verify runs only for the current run with its token.
func TestCurrent(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	run, task, err := e.svc.Current(ctx, "r2", curToken)
	if err != nil || run.ID != "r2" || task.ID != "t1" {
		t.Fatalf("Current(r2) = %s, %s, %v; want r2 of t1", run.ID, task.ID, err)
	}
	if _, _, err := e.svc.Current(ctx, "r1", oldToken); !errors.Is(err, ErrStaleRun) {
		t.Errorf("Current(r1) = %v, want ErrStaleRun", err)
	}
	if _, _, err := e.svc.Current(ctx, "r2", oldToken); !errors.Is(err, ErrToken) {
		t.Errorf("Current(r2) with r1's token = %v, want ErrToken", err)
	}
}

// TestRefuseCommits covers SCENARIOS OC-18: a worker kind that opens its own PR cannot report committed.
func TestRefuseCommits(t *testing.T) {
	ctx := context.Background()
	commit := model.Result{Kind: model.ResultCommitted, Branch: branchX}
	byKind := func(allowed string) func(model.Task) (string, bool) {
		return func(task model.Task) (string, bool) { return "claude", allowed == "claude" }
	}
	t.Run("OC-18_a_claude_worker_is_refused_with_a_hint_and_nothing_is_recorded", func(t *testing.T) {
		e := newEnv(t)
		e.svc.RefuseCommits(byKind("opencode"))
		err := e.svc.Report(ctx, "r2", curToken, commit)
		if !errors.Is(err, ErrCommitRefused) {
			t.Fatalf("Report = %v, want ErrCommitRefused", err)
		}
		for _, want := range []string{"a claude worker does not commit without a PR", "keep working", "verify", "push",
			"report done_pr with its number"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q, want it to say %q", err, want)
			}
		}
		if r := e.result(t, "r2"); r != nil {
			t.Errorf("result = %+v, want none", r)
		}
		if got := e.events(t, model.EventResultReported); len(got) != 0 {
			t.Errorf("result_reported events = %v, want none", got)
		}
	})
	t.Run("OC-18_other_results_of_a_claude_worker_are_taken", func(t *testing.T) {
		e := newEnv(t)
		e.svc.RefuseCommits(byKind("opencode"))
		done := model.Result{Kind: model.ResultDonePR, PR: 42}
		if err := e.svc.Report(ctx, "r2", curToken, done); err != nil {
			t.Fatalf("Report = %v, want done_pr taken", err)
		}
	})
	t.Run("OC-18_an_opencode_worker_commits", func(t *testing.T) {
		e := newEnv(t)
		e.svc.RefuseCommits(byKind("claude"))
		if err := e.svc.Report(ctx, "r2", curToken, commit); err != nil {
			t.Fatalf("Report = %v, want committed taken", err)
		}
	})
}

// TestSecondResultIsLate covers SCENARIOS WD-15: a further result on a reported run is a late result, never an overwrite.
func TestSecondResultIsLate(t *testing.T) {
	first := model.Result{Kind: model.ResultDonePR, PR: 42}
	for _, second := range []model.Result{
		{Kind: model.ResultBlocked, Text: textStuck, Reason: model.ReasonNeedsDecision},
		{Kind: model.ResultPushed, Branch: branchX},
		{Kind: model.ResultNothing, Text: "nothing to do"},
	} {
		t.Run("WD-15_"+string(second.Kind), func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			if err := e.svc.Report(ctx, "r2", curToken, first); err != nil {
				t.Fatalf("first Report = %v", err)
			}
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
					return err
				}
				if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
					return err
				}
				return tx.SetRunState(ctx, "r2", model.RunReported, "")
			}); err != nil {
				t.Fatalf("SetTaskState: %v", err)
			}
			e.clk.Advance(2 * time.Second)
			err := e.svc.Report(ctx, "r2", curToken, second)
			if !errors.Is(err, ErrResultStands) {
				t.Fatalf("second Report = %v, want ErrResultStands", err)
			}
			if !strings.Contains(err.Error(), "first result stands") {
				t.Errorf("error %q does not say the first result stands", err)
			}
			if diff := cmp.Diff(&first, e.result(t, "r2")); diff != "" {
				t.Errorf("run result (-want +got):\n%s", diff)
			}
			got := e.events(t, model.EventLateResult)
			if len(got) != 1 || got[0].RunID != "r2" || got[0].Detail != string(second.Kind) {
				t.Errorf("late_result events = %v, want one of r2 (%s)", got, second.Kind)
			}
			if got := e.events(t, model.EventResultReported); len(got) != 1 {
				t.Errorf("result_reported events = %d, want 1", len(got))
			}
		})
	}
}

// gate puts t1 into gating with r2 reported, as the scheduler does after a done_pr.
func (e *env) gate(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.SetTaskState(ctx, "t1", model.TaskRunning, ""); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, "t1", model.TaskGating, ""); err != nil {
			return err
		}
		return tx.SetRunState(ctx, "r2", model.RunReported, "")
	}); err != nil {
		t.Fatalf("gate: %v", err)
	}
}

// TestIdenticalResultIsUnchanged: see SCENARIOS WD-18, WD-19: the same result again, also one that differs only
// in whitespace, is ErrUnchanged with no event and no state change; a different one is handled as WD-15.
func TestIdenticalResultIsUnchanged(t *testing.T) {
	blocked := model.Result{Kind: model.ResultBlocked, Text: textStuck, Reason: model.ReasonNeedsDecision}
	cases := []struct {
		name          string
		first, second model.Result
		unchanged     bool
	}{
		{"WD-18_same_done_pr", model.Result{Kind: model.ResultDonePR, PR: 42}, model.Result{Kind: model.ResultDonePR, PR: 42}, true},
		{"WD-19_whitespace_only", blocked, model.Result{Kind: model.ResultBlocked, Text: "  stuck \n",
			Reason: " needs_decision "}, true},
		{"WD-18_different_pr", model.Result{Kind: model.ResultDonePR, PR: 42}, model.Result{Kind: model.ResultDonePR, PR: 43}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			if err := e.svc.Report(ctx, "r2", curToken, tc.first); err != nil {
				t.Fatalf("first Report = %v", err)
			}
			e.gate(t)
			err := e.svc.Report(ctx, "r2", curToken, tc.second)
			late := e.events(t, model.EventLateResult)
			if tc.unchanged {
				if !errors.Is(err, ErrUnchanged) {
					t.Fatalf("second Report = %v, want ErrUnchanged", err)
				}
				if len(late) != 0 {
					t.Errorf("late_result events = %d, want 0", len(late))
				}
			} else {
				if !errors.Is(err, ErrResultStands) {
					t.Fatalf("second Report = %v, want ErrResultStands", err)
				}
				if len(late) != 1 {
					t.Errorf("late_result events = %d, want 1", len(late))
				}
			}
			if got := e.events(t, model.EventResultReported); len(got) != 1 {
				t.Errorf("result_reported events = %d, want 1", len(got))
			}
			if diff := cmp.Diff(&tc.first, e.result(t, "r2")); diff != "" {
				t.Errorf("run result (-want +got):\n%s", diff)
			}
		})
	}
}

// TestLateResultOncePerKind: see SCENARIOS WD-20: a further late result of one kind on a run writes nothing.
func TestLateResultOncePerKind(t *testing.T) {
	ctx := context.Background()
	t.Run("reported_run", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(ctx, "r2", curToken, model.Result{Kind: model.ResultDonePR, PR: 42}); err != nil {
			t.Fatalf("first Report = %v", err)
		}
		e.gate(t)
		blocked := func(text string) model.Result {
			return model.Result{Kind: model.ResultBlocked, Text: text, Reason: model.ReasonNeedsDecision}
		}
		if err := e.svc.Report(ctx, "r2", curToken, blocked("a")); !errors.Is(err, ErrResultStands) {
			t.Fatalf("second Report = %v, want ErrResultStands", err)
		}
		if err := e.svc.Report(ctx, "r2", curToken, blocked("b")); !errors.Is(err, ErrUnchanged) {
			t.Fatalf("third Report = %v, want ErrUnchanged", err)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 {
			t.Errorf("late_result events = %d, want 1", len(got))
		}
		if err := e.svc.Report(ctx, "r2", curToken, model.Result{Kind: model.ResultNothing, Text: "n"}); !errors.Is(err, ErrResultStands) {
			t.Fatalf("other kind Report = %v, want ErrResultStands", err)
		}
		if got := e.events(t, model.EventLateResult); len(got) != 2 {
			t.Errorf("late_result events = %d, want 2 (one per kind)", len(got))
		}
	})
	t.Run("handed_over_run", func(t *testing.T) {
		e := newEnv(t)
		for i, want := range []error{nil, ErrUnchanged} {
			err := e.svc.Report(ctx, "r1", oldToken, model.Result{Kind: model.ResultNothing, Text: "late " + string(rune('a'+i))})
			if !errors.Is(err, want) {
				t.Fatalf("Report %d = %v, want %v", i, err, want)
			}
		}
		if got := e.events(t, model.EventLateResult); len(got) != 1 {
			t.Errorf("late_result events = %d, want 1", len(got))
		}
	})
}

// TestUnchangedCheckStoreError: see SCENARIOS WD-21: an unreadable store is an error, never ErrUnchanged.
func TestUnchangedCheckStoreError(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	res := model.Result{Kind: model.ResultDonePR, PR: 42}
	if err := e.svc.Report(ctx, "r2", curToken, res); err != nil {
		t.Fatalf("first Report = %v", err)
	}
	e.gate(t)
	if err := e.st.Close(); err != nil {
		t.Fatal(err)
	}
	err := e.svc.Report(ctx, "r2", curToken, res)
	if err == nil || errors.Is(err, ErrUnchanged) || errors.Is(err, ErrResultStands) {
		t.Fatalf("Report on a closed store = %v, want a plain error", err)
	}
}
