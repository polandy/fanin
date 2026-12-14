package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// needRig books one finished run per entry of billable, each with its tokens as uncached input over two worker
// phases, for project, shape pr and model mdl; a live run and a run of another model are booked as noise.
func needRig(t *testing.T, mdl string, billable ...int64) *Store {
	t.Helper()
	s, _ := newStore(t)
	ctx := context.Background()
	book := func(id string, mdl string, tokens int64, ended bool) {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, task(id)); err != nil {
				return err
			}
			run := model.RunID(id + "-run-1")
			if err := tx.CreateRun(ctx, model.Run{ID: run, TaskID: model.TaskID(id), Number: 1}); err != nil {
				return err
			}
			for _, ph := range []model.Phase{model.PhaseImplementation, model.PhaseFix} {
				if err := tx.AddTokenUsage(ctx, model.TokenUsage{Project: project, TaskID: model.TaskID(id), RunID: run,
					Model: mdl, Phase: ph, Label: "worker", TokenCount: model.TokenCount{Input: tokens / 2}}); err != nil {
					return err
				}
			}
			return nil
		})
		if ended {
			if _, err := s.db.ExecContext(ctx, `UPDATE runs SET ended_at = 1 WHERE id = ?`, id+"-run-1"); err != nil {
				t.Fatal(err)
			}
		}
	}
	for i, b := range billable {
		book(fmt.Sprintf("n%d", i), mdl, b, true)
	}
	book("live", mdl, 1_000_000_000, false)
	book("other", "haiku", 1_000_000_000, true)
	return s
}

// TestNeedTokens covers SCENARIOS QD-3: the need is the median billable tokens of finished runs of the same
// project, shape and model, once there are MinNeedRuns of them.
func TestNeedTokens(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		billable []int64
		want     int64
		ok       bool
	}{
		{"QD-3_odd_count_takes_the_middle_run", []int64{100, 900, 300}, 300, true},
		{"QD-3_even_count_takes_the_mean_of_the_middle_runs", []int64{100, 200, 400, 1000}, 300, true},
		{"QD-3_fewer_runs_than_the_minimum_give_no_estimate", []int64{100, 200}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := needRig(t, "opus", tc.billable...)
			got, ok, err := s.NeedTokens(ctx, project, model.ShapePR, "opus", 3)
			if err != nil || got != tc.want || ok != tc.ok {
				t.Errorf("NeedTokens = %d, %v, %v; want %d, %v", got, ok, err, tc.want, tc.ok)
			}
		})
	}
	t.Run("QD-3_an_unreadable_ledger_is_an_error", func(t *testing.T) {
		s := needRig(t, "opus", 1, 2, 3)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.NeedTokens(ctx, project, model.ShapePR, "opus", 3); err == nil {
			t.Error("NeedTokens on a closed store = nil, want an error")
		}
	})
}
