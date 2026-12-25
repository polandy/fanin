package report

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// branchB is a branch no stored result names.
const branchB = "feat/b"

// marks counts the notes of a dropped report.
func (e *env) marks(t *testing.T) int {
	t.Helper()
	n := 0
	for _, ev := range e.events(t, model.EventProgress) {
		if ev.RunID == "r2" && ev.Attrs[model.AttrReportDropped] == model.AttrTrue {
			n++
		}
	}
	return n
}

// TestDroppedReportIsNotedSC54: a report that is neither stored nor equal to the stored one leaves one note per run
// (SCENARIOS SC-54).
func TestDroppedReportIsNotedSC54(t *testing.T) {
	done := model.Result{Kind: model.ResultDonePR, PR: 42}
	onB := model.Result{Kind: model.ResultDonePR, PR: 42, Branch: branchB}
	again := model.Result{Kind: model.ResultDonePR, PR: 42, Text: "done again"}
	commit := model.Result{Kind: model.ResultCommitted, Branch: branchB}
	end := func(state model.RunState) func(*testing.T, *env) {
		return func(t *testing.T, e *env) {
			t.Helper()
			if err := e.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				return tx.SetRunState(ctx, "r2", state, "ended")
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := []struct {
		name  string
		first *model.Result
		edit  func(*testing.T, *env)
		token string
		res   model.Result
		want  error
		marks int
	}{
		{"SC-54_a_done_pr_of_the_reported_pr_on_another_branch", &done, nil, curToken, onB, ErrUnchanged, 1},
		{"SC-54_the_same_result_again", &done, nil, curToken, done, ErrUnchanged, 0},
		{"SC-54_the_same_pr_with_another_text", &done, nil, curToken, again, ErrUnchanged, 0},
		{"SC-54_a_malformed_done_pr_that_names_nothing", nil, nil, curToken, model.Result{Kind: model.ResultDonePR},
			model.ErrInvalidResult, 0},
		{"SC-54_a_malformed_blocked", nil, nil, curToken, model.Result{Kind: model.ResultBlocked, Text: "x"},
			model.ErrInvalidResult, 0},
		{"SC-54_a_malformed_done_pr_that_names_a_branch", nil, nil, curToken,
			model.Result{Kind: model.ResultDonePR, Branch: branchB}, model.ErrInvalidResult, 1},
		{"SC-54_a_refused_commit", nil, func(_ *testing.T, e *env) {
			e.svc.RefuseCommits(func(model.Task) (string, bool) { return "worker", false })
		}, curToken, commit, ErrCommitRefused, 1},
		{"SC-54_a_report_of_an_ended_run", nil, end(model.RunFailed), curToken, onB, ErrStaleRun, 1},
		{"SC-54_a_wrong_token", nil, nil, "guess", onB, ErrToken, 0},
		{"SC-54_an_ended_task", nil, func(t *testing.T, e *env) {
			end(model.RunFailed)(t, e)
			if err := e.st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
				return tx.SetTaskState(ctx, "t1", model.TaskCanceled, "cancel")
			}); err != nil {
				t.Fatal(err)
			}
		}, curToken, onB, ErrStaleRun, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			if tc.first != nil {
				if err := e.report(*tc.first); err != nil {
					t.Fatal(err)
				}
			}
			if tc.edit != nil {
				tc.edit(t, e)
			}
			for range 2 {
				if err := e.svc.Report(t.Context(), "r2", tc.token, tc.res); !errors.Is(err, tc.want) {
					t.Fatalf("Report = %v, want %v", err, tc.want)
				}
			}
			if got := e.marks(t); got != tc.marks {
				t.Errorf("notes of a dropped report = %d, want %d", got, tc.marks)
			}
		})
	}

	t.Run("SC-54_a_note_that_cannot_be_kept_is_the_error", func(t *testing.T) {
		e := newEnv(t)
		if err := e.report(done); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", "file:"+e.path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER fault_note BEFORE INSERT ON events
			BEGIN SELECT RAISE(ABORT, 'injected fault'); END`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if err := e.report(onB); err == nil || !strings.Contains(err.Error(), "report it again") {
			t.Errorf("Report = %v, want the store's error with the fix", err)
		}
	})
	t.Run("SC-54_an_unknown_run", func(t *testing.T) {
		e := newEnv(t)
		if err := e.svc.Report(t.Context(), "r9", curToken, onB); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("Report = %v, want %v", err, store.ErrNotFound)
		}
	})
}
