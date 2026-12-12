package store

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

// TestBatchedReadsAC7: see SCENARIOS AC-7. The done ids, newest gate verdicts and recent decisions come in one read.
func TestBatchedReadsAC7(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		for _, id := range []string{"a", "b"} {
			if err := tx.CreateTask(ctx, task(id)); err != nil {
				return err
			}
		}
		for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
			if err := tx.SetTaskState(ctx, "a", st, ""); err != nil {
				return err
			}
		}
		for _, d := range []string{"verdict-1", "verdict-2"} {
			if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateVerdict, Project: project, TaskID: "a", Detail: d}); err != nil {
				return err
			}
		}
		_, err := tx.AddDecision(ctx, model.Decision{TaskID: "a", RunID: "r1", Project: project, Question: "q",
			Options: []model.Option{{Label: "x"}, {Label: "y"}}, Chosen: 1, Why: "w"})
		return err
	})
	t.Run("AC-7_done_ids_of_picks_the_done_ones", func(t *testing.T) {
		got, err := s.DoneIDsOf(ctx, []model.TaskID{"a", "b", "none"})
		if err != nil || len(got) != 1 || !got["a"] {
			t.Errorf("DoneIDsOf = %v, %v; want only a", got, err)
		}
		if got, err := s.DoneIDsOf(ctx, nil); err != nil || len(got) != 0 {
			t.Errorf("DoneIDsOf(nil) = %v, %v; want empty", got, err)
		}
	})
	t.Run("AC-7_latest_verdicts_of_keeps_the_newest_per_task", func(t *testing.T) {
		got, err := s.LatestVerdictsOf(ctx, []model.TaskID{"a", "b"})
		if err != nil || len(got) != 1 || got["a"].Detail != "verdict-2" {
			t.Errorf("LatestVerdictsOf = %v, %v; want a's second verdict only", got, err)
		}
		if got, err := s.LatestVerdictsOf(ctx, nil); err != nil || len(got) != 0 {
			t.Errorf("LatestVerdictsOf(nil) = %v, %v; want empty", got, err)
		}
	})
	t.Run("AC-9_recent_decisions_count_all", func(t *testing.T) {
		ds, total, err := s.RecentDecisions(ctx, 5)
		if err != nil || len(ds) != 1 || total != 1 {
			t.Errorf("RecentDecisions = %d decisions, total %d, %v; want 1, 1", len(ds), total, err)
		}
	})
	t.Run("AC-8_a_closed_store_is_an_error", func(t *testing.T) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DoneIDsOf(ctx, []model.TaskID{"a"}); err == nil {
			t.Error("DoneIDsOf on a closed store: nil error")
		}
		if _, err := s.LatestVerdictsOf(ctx, []model.TaskID{"a"}); err == nil {
			t.Error("LatestVerdictsOf on a closed store: nil error")
		}
		if _, _, err := s.RecentDecisions(ctx, 5); err == nil {
			t.Error("RecentDecisions on a closed store: nil error")
		}
	})
}

// TestQueriesCountsReads: see SCENARIOS AC-7. Queries counts every read the store runs.
func TestQueriesCountsReads(t *testing.T) {
	s, _ := newStore(t)
	before := s.Queries()
	if _, err := s.OpenTasks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.Queries() - before; got != 1 {
		t.Errorf("Queries grew by %d for one read, want 1", got)
	}
}

// TestDoneSinceOmitsOlderAC6: see SCENARIOS AC-6. A done task before since is not listed but counted.
func TestDoneSinceOmitsOlderAC6(t *testing.T) {
	s, clk := newStore(t)
	for _, id := range []string{"done-old", "done-new"} {
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, task(id)); err != nil {
				return err
			}
			for _, st := range []model.TaskState{model.TaskRunning, model.TaskGating, model.TaskDone} {
				if err := tx.SetTaskState(ctx, model.TaskID(id), st, ""); err != nil {
					return err
				}
			}
			return nil
		})
		clk.Advance(2 * lease)
	}
	got, omitted, err := s.DoneSince(context.Background(), t0.Add(lease+1), 10)
	if err != nil || len(got) != 1 || got[0].ID != "done-new" || omitted != 1 {
		t.Errorf("DoneSince = %v omitted %d, %v; want done-new only and 1 omitted", got, omitted, err)
	}
}
