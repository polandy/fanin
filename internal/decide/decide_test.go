package decide

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/pkg/faninmcp"
)

const (
	proj      = "alpha"
	taskID    = model.TaskID("t1")
	runID     = model.RunID("r1")
	testToken = "run-secret"
)

func newEnv(t *testing.T, labels ...string) (*store.Store, *Service) {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewManual(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC))
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "fanin.db"), clk)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: taskID, Project: proj, Title: "build", Shape: model.ShapePR,
			Labels: labels}); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, taskID, model.TaskRunning, ""); err != nil {
			return err
		}
		return tx.CreateRun(ctx, model.Run{ID: runID, TaskID: taskID, Number: 1, Token: testToken})
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	svc, err := New(Deps{Runs: report.New(st, clk, nil), Store: st})
	if err != nil {
		t.Fatal(err)
	}
	return st, svc
}

func routine() faninmcp.Decide {
	return faninmcp.Decide{Question: "name the helper parse or read?", Chosen: 2, Why: "matches the package", Routine: true,
		Options: []faninmcp.AskOption{{Label: "parse"}, {Label: "read"}}}
}

func events(t *testing.T, st *store.Store) []model.Event {
	t.Helper()
	evs, err := st.Events(context.Background(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestDecide(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-40_a_decision_never_opens_a_question_nor_moves_the_task", func(t *testing.T) {
		st, svc := newEnv(t)
		before := len(events(t, st))
		res, err := svc.Decide(ctx, runID, testToken, routine())
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		d, err := st.Decision(ctx, res.DecisionID)
		if err != nil {
			t.Fatal(err)
		}
		if d.State != model.DecisionPending || d.Chosen != 1 || d.TaskID != taskID || d.RunID != runID || d.Project != proj {
			t.Errorf("decision = %+v, want open, chosen index 1 on %s/%s", d, taskID, runID)
		}
		if qs, err := st.OpenQuestions(ctx); err != nil || len(qs) != 0 {
			t.Errorf("open questions = %v (%v), want none", qs, err)
		}
		if task, err := st.Task(ctx, taskID); err != nil || task.State != model.TaskRunning {
			t.Errorf("task = %s (%v), want running", task.State, err)
		}
		evs := events(t, st)
		if len(evs) != before+1 || evs[len(evs)-1].Type != model.EventWorkerDecided {
			t.Errorf("events = %d (last %s), want %d with a worker_decided last", len(evs), evs[len(evs)-1].Type, before+1)
		}
	})
	t.Run("OA-41_AU-29_a_high_impact_task_is_refused_and_records_nothing", func(t *testing.T) {
		for _, label := range []string{"release", "high-impact", "secrets", "deletion", "deploy"} {
			st, svc := newEnv(t, "docs", label)
			before := len(events(t, st))
			_, err := svc.Decide(ctx, runID, testToken, routine())
			if !errors.Is(err, ErrHighImpact) {
				t.Fatalf("%s: err = %v, want ErrHighImpact", label, err)
			}
			if got := err.Error(); !contains(got, faninmcp.DecideRefusalHint) {
				t.Errorf("%s: error %q does not tell the worker to use fanin_ask", label, got)
			}
			ds, derr := st.Decisions(ctx, false)
			if derr != nil || len(ds) != 0 {
				t.Errorf("%s: decisions = %v (%v), want none", label, ds, derr)
			}
			if got := len(events(t, st)); got != before {
				t.Errorf("%s: events = %d, want %d", label, got, before)
			}
		}
	})
	t.Run("OA-41_invalid_input_is_refused_and_records_nothing", func(t *testing.T) {
		notRoutine := routine()
		notRoutine.Routine = false
		oneOption := routine()
		oneOption.Options = oneOption.Options[:1]
		badChoice := routine()
		badChoice.Chosen = 3
		noWhy := routine()
		noWhy.Why = " "
		for name, tc := range map[string]struct {
			in   faninmcp.Decide
			want error
		}{
			"not_routine": {notRoutine, ErrNotRoutine},
			"one_option":  {oneOption, model.ErrInvalidDecision},
			"bad_choice":  {badChoice, model.ErrInvalidDecision},
			"no_why":      {noWhy, model.ErrInvalidDecision},
		} {
			st, svc := newEnv(t)
			if _, err := svc.Decide(ctx, runID, testToken, tc.in); !errors.Is(err, tc.want) {
				t.Errorf("%s: err = %v, want %v", name, err, tc.want)
			}
			if ds, err := st.Decisions(ctx, false); err != nil || len(ds) != 0 {
				t.Errorf("%s: decisions = %v (%v), want none", name, ds, err)
			}
		}
	})
	t.Run("OA-41_a_wrong_token_is_refused", func(t *testing.T) {
		st, svc := newEnv(t)
		if _, err := svc.Decide(ctx, runID, "wrong", routine()); !errors.Is(err, report.ErrToken) {
			t.Errorf("err = %v, want report.ErrToken", err)
		}
		if ds, err := st.Decisions(ctx, false); err != nil || len(ds) != 0 {
			t.Errorf("decisions = %v (%v), want none", ds, err)
		}
	})
	t.Run("OA-40_missing_collaborator_is_ErrDeps", func(t *testing.T) {
		if _, err := New(Deps{}); !errors.Is(err, ErrDeps) {
			t.Errorf("err = %v, want ErrDeps", err)
		}
	})
}

// TestDecideImportant covers SCENARIOS OA-46: the important flag reaches the stored decision.
func TestDecideImportant(t *testing.T) {
	ctx := context.Background()
	st, svc := newEnv(t)
	in := routine()
	in.Important = true
	res, err := svc.Decide(ctx, runID, testToken, in)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if d, err := st.Decision(ctx, res.DecisionID); err != nil || !d.Important {
		t.Errorf("decision = %+v, %v; want important", d, err)
	}
	plain, err := svc.Decide(ctx, runID, testToken, routine())
	if err != nil {
		t.Fatal(err)
	}
	if d, err := st.Decision(ctx, plain.DecisionID); err != nil || d.Important {
		t.Errorf("decision = %+v, %v; want not important", d, err)
	}
}

func TestDecisionsListByState(t *testing.T) {
	ctx := context.Background()
	st, svc := newEnv(t)
	var ids []string
	for range 2 {
		res, err := svc.Decide(ctx, runID, testToken, routine())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.DecisionID)
	}
	if err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.ResolveDecision(ctx, ids[0], model.DecisionConfirmed, "", "")
	}); err != nil {
		t.Fatal(err)
	}
	open, err := st.Decisions(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range open {
		got = append(got, d.ID)
	}
	if diff := cmp.Diff(ids[1:], got); diff != "" {
		t.Errorf("open decisions (-want +got):\n%s", diff)
	}
	all, err := st.Decisions(ctx, false)
	if err != nil || len(all) != 2 {
		t.Errorf("all decisions = %d (%v), want 2", len(all), err)
	}
	t.Run("OA-43_a_resolved_decision_resolves_no_second_time", func(t *testing.T) {
		err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.ResolveDecision(ctx, ids[0], model.DecisionConfirmed, "", "")
		})
		if !errors.Is(err, store.ErrNotFound) {
			t.Errorf("err = %v, want store.ErrNotFound", err)
		}
	})
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
