package store

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// saveFollowUps saves followUps as one review round of parent's PR and returns what became of them.
func saveFollowUps(t *testing.T, s *Store, parent model.Task, followUps ...model.Blocker) FollowUpTasks {
	t.Helper()
	var got FollowUpTasks
	mustTx(t, s, func(ctx context.Context, tx *Tx) error {
		var err error
		got, err = tx.SaveBlockers(ctx, parent, 7, followUps, followUps, model.BlockerProgress{Rounds: 1})
		return err
	})
	return got
}

// followUpTitles lists the titles of the project's queued follow-up tasks, oldest first.
func followUpTitles(t *testing.T, s *Store, project string) []string {
	t.Helper()
	tasks, err := s.ProjectTasks(context.Background(), project)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, task := range tasks {
		if task.State == model.TaskQueued && strings.HasPrefix(task.Title, FollowUpTitle) {
			out = append(out, task.Title)
		}
	}
	return out
}

// see SCENARIOS OC-28
func TestFollowUpTasks(t *testing.T) {
	ctx := context.Background()
	parent := model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}
	open := func(t *testing.T) *Store {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, parent) })
		return s
	}
	t.Run("OC-28_only_a_follow_up_with_a_known_impact_queues_a_task", func(t *testing.T) {
		s := open(t)
		var in []model.Blocker
		var want []string
		for _, impact := range model.AllBlockerImpacts {
			in = append(in, impactBlocker("I-"+string(impact), impact))
			want = append(want, FollowUpTitle+"s I-"+string(impact))
		}
		in = append(in, impactBlocker("N1", ""), impactBlocker("N2", "nit"))
		got := saveFollowUps(t, s, parent, in...)
		if diff := cmp.Diff(want, followUpTitles(t, s, cursorAlpha)); diff != "" {
			t.Errorf("queued titles (-want +got):\n%s", diff)
		}
		if len(got.Queued) != len(want) {
			t.Errorf("Queued = %v, want %d tasks", got.Queued, len(want))
		}
		if diff := cmp.Diff([]string{"N1", "N2"}, got.NoImpact); diff != "" {
			t.Errorf("NoImpact (-want +got):\n%s", diff)
		}
		l, _, err := s.BlockerLedger(ctx, cursorAlpha, 7)
		if err != nil || len(l) != len(in) {
			t.Errorf("ledger = %+v, %v; want every follow-up kept", l, err)
		}
	})
	t.Run("OC-28_the_same_title_queues_one_task_while_it_is_open", func(t *testing.T) {
		s := open(t)
		first, second := impactBlocker("B1", model.ImpactDataLoss), impactBlocker("B2", model.ImpactSecurity)
		second.Summary = first.Summary
		got := saveFollowUps(t, s, parent, first, second)
		if diff := cmp.Diff([]string{"B2"}, got.Duplicate); diff != "" || len(got.Queued) != 1 {
			t.Fatalf("one round = %+v, want one task and B2 a duplicate", got)
		}
		if later := saveFollowUps(t, s, parent, first); len(later.Queued) != 0 || len(later.Duplicate) != 1 {
			t.Errorf("a later round = %+v, want a duplicate", later)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, got.Queued[0], model.TaskCanceled, "test")
		})
		if again := saveFollowUps(t, s, parent, first); len(again.Queued) != 1 {
			t.Errorf("after the first task ended = %+v, want a new task", again)
		}
	})
	t.Run("OC-28_an_open_task_of_another_project_is_no_duplicate", func(t *testing.T) {
		s := open(t)
		b := impactBlocker("B1", model.ImpactDataLoss)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "o1", Project: "other", Title: FollowUpTitle + b.Summary,
				Shape: model.ShapePR})
		})
		if got := saveFollowUps(t, s, parent, b); len(got.Queued) != 1 {
			t.Errorf("follow-ups = %+v, want one queued task", got)
		}
	})
	t.Run("OC-28_an_unreadable_task_list_is_an_error", func(t *testing.T) {
		s := open(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			gone, cancel := context.WithCancel(ctx)
			cancel()
			_, err := tx.openTitle(gone, cursorAlpha, "x")
			return err
		})
		if err == nil {
			t.Error("openTitle on a canceled read succeeded, want an error")
		}
	})
	t.Run("OC-25_a_ledger_stored_without_the_impact_field_reads", func(t *testing.T) {
		s := open(t)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO blocker_ledgers (project, pr, task_id, ledger, rounds, stalled, updated_at)
			VALUES (?, 7, 't1', '[{"id":"B1","class":"follow-up","summary":"s","evidence":"e","acceptance":"a","status":"open"}]', 1, 0, 0)`,
			cursorAlpha); err != nil {
			t.Fatal(err)
		}
		l, _, err := s.BlockerLedger(ctx, cursorAlpha, 7)
		if err != nil || len(l) != 1 || l[0].Impact.Valid() {
			t.Errorf("BlockerLedger = %+v, %v; want B1 without an impact", l, err)
		}
	})
}
