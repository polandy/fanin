package store

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/ledger"
	"github.com/polandy/fanin/internal/model"
)

func blocker(id string, class model.BlockerClass, status model.BlockerStatus) model.Blocker {
	return model.Blocker{ID: id, Class: class, Summary: "s " + id, Evidence: "x.go:1", Acceptance: "a " + id,
		Status: status}
}

// impactBlocker is an open follow-up with an impact.
func impactBlocker(id string, impact model.BlockerImpact) model.Blocker {
	b := blocker(id, model.BlockerFollowUp, model.BlockerOpen)
	b.Impact = impact
	return b
}

// TestBlockerLedger covers SCENARIOS OC-25 to OC-28: the ledger and its progress are stored per PR and a
// follow-up blocker becomes a queued task in the same transaction.
func TestBlockerLedger(t *testing.T) {
	ctx := context.Background()
	parent := model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}
	t.Run("OC-25_a_PR_without_a_ledger_reads_empty", func(t *testing.T) {
		s, _ := newStore(t)
		got, prog, err := s.BlockerLedger(ctx, cursorAlpha, 7)
		if err != nil || len(got) != 0 || prog != (model.BlockerProgress{}) {
			t.Fatalf("BlockerLedger = %+v, %+v, %v; want empty", got, prog, err)
		}
	})
	t.Run("OC-25_the_ledger_and_progress_are_stored_per_PR", func(t *testing.T) {
		s, _ := newStore(t)
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{
			blocker("B1", model.BlockerMustFix, model.BlockerOpen)})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			_, err := tx.SaveBlockers(ctx, parent, 7, out.Ledger, out.FollowUps, out.Progress)
			return err
		})
		got, prog, err := s.BlockerLedger(ctx, cursorAlpha, 7)
		if err != nil {
			t.Fatalf("BlockerLedger: %v", err)
		}
		if diff := cmp.Diff(out.Ledger[0].ID, got[0].ID); diff != "" || prog != out.Progress {
			t.Errorf("ledger %+v progress %+v, want %+v %+v", got, prog, out.Ledger, out.Progress)
		}
		if other, _, err := s.BlockerLedger(ctx, cursorAlpha, 8); err != nil || len(other) != 0 {
			t.Errorf("PR 8 ledger = %+v, %v; want none", other, err)
		}
	})
	t.Run("OC-28_a_follow_up_becomes_a_queued_task_in_the_same_transaction", func(t *testing.T) {
		s, _ := newStore(t)
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{
			blocker("B1", model.BlockerMustFix, model.BlockerOpen), impactBlocker("B2", model.ImpactWrongBehaviour)})
		var ids []model.TaskID
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			got, err := tx.SaveBlockers(ctx, parent, 7, out.Ledger, out.FollowUps, out.Progress)
			ids = got.Queued
			return err
		})
		if len(ids) != 1 {
			t.Fatalf("follow-up tasks = %v, want 1", ids)
		}
		task, err := s.Task(ctx, ids[0])
		if err != nil || task.State != model.TaskQueued || task.Project != cursorAlpha || task.Shape != model.ShapePR {
			t.Fatalf("Task = %+v, %v; want a queued PR task of the project", task, err)
		}
		// OC-45: it spawns with its own prompt, never through the todo picker.
		if !task.OwnerTask || !strings.HasPrefix(task.Prompt, task.Title) {
			t.Errorf("Task = %+v; want an owner task whose prompt starts with its title", task)
		}
	})
	t.Run("OC-28_a_failed_save_leaves_neither_ledger_nor_task", func(t *testing.T) {
		s, _ := newStore(t)
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{impactBlocker("B2", model.ImpactWrongBehaviour)})
		bad := parent
		bad.Project = ""
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			if _, err := tx.SaveBlockers(ctx, bad, 7, out.Ledger, out.FollowUps, out.Progress); err != nil {
				return err
			}
			return nil
		})
		if err == nil {
			t.Fatal("SaveBlockers with no project succeeded, want an error")
		}
		if got, _, err := s.BlockerLedger(ctx, cursorAlpha, 7); err != nil || len(got) != 0 {
			t.Errorf("ledger = %+v, %v; want none", got, err)
		}
	})
	t.Run("OC-25_a_second_round_replaces_the_first_and_reads_inside_the_transaction", func(t *testing.T) {
		s, _ := newStore(t)
		first := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{blocker("B1", model.BlockerMustFix, model.BlockerOpen)})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			_, err := tx.SaveBlockers(ctx, parent, 7, first.Ledger, first.FollowUps, first.Progress)
			return err
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			prev, prog, err := tx.BlockerLedger(ctx, cursorAlpha, 7)
			if err != nil {
				return err
			}
			second := ledger.Apply(prev, prog, []model.Blocker{blocker("B1", model.BlockerMustFix, model.BlockerDone)})
			_, err = tx.SaveBlockers(ctx, parent, 7, second.Ledger, second.FollowUps, second.Progress)
			return err
		})
		got, prog, err := s.BlockerLedger(ctx, cursorAlpha, 7)
		if err != nil || len(got) != 1 || got[0].Status != model.BlockerDone || prog.Rounds != 2 {
			t.Errorf("BlockerLedger = %+v, %+v, %v; want B1 done after 2 rounds", got, prog, err)
		}
	})
	t.Run("OC-25_an_unreadable_stored_ledger_is_an_error_not_an_empty_one", func(t *testing.T) {
		s, _ := newStore(t)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO blocker_ledgers (project, pr, task_id, ledger, rounds, stalled, updated_at)
			VALUES (?, 7, 't1', 'not json', 1, 0, 0)`,
			cursorAlpha); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.BlockerLedger(ctx, cursorAlpha, 7); err == nil {
			t.Error("BlockerLedger with a corrupt row = nil error, want one")
		}
	})
}

// TestDescriptionSeen covers SCENARIOS OC-30: the description fingerprint of a review is stored with the ledger.
func TestDescriptionSeen(t *testing.T) {
	ctx := context.Background()
	parent := model.Task{ID: "t1", Project: cursorAlpha, Title: buildTitle, Shape: model.ShapePR}
	t.Run("OC-30_the_fingerprint_is_stored_and_cleared", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			if _, err := tx.SaveBlockers(ctx, parent, 7, nil, nil, model.BlockerProgress{}); err != nil {
				return err
			}
			return tx.SaveDescriptionSeen(ctx, parent.ID, cursorAlpha, 7, "fp")
		})
		if got, err := s.DescriptionSeen(ctx, cursorAlpha, 7); err != nil || got != "fp" {
			t.Fatalf("DescriptionSeen = %q, %v; want fp", got, err)
		}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SaveDescriptionSeen(ctx, parent.ID, cursorAlpha, 7, "")
		})
		if got, err := s.DescriptionSeen(ctx, cursorAlpha, 7); err != nil || got != "" {
			t.Fatalf("DescriptionSeen = %q, %v; want empty after a clear", got, err)
		}
	})
	t.Run("OC-30_the_fingerprint_is_stored_without_a_ledger_row", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			return tx.SaveDescriptionSeen(ctx, parent.ID, cursorAlpha, 7, "fp")
		})
		if got, err := s.DescriptionSeen(ctx, cursorAlpha, 7); err != nil || got != "fp" {
			t.Fatalf("DescriptionSeen = %q, %v; want fp", got, err)
		}
	})
	t.Run("OC-30_a_PR_without_a_ledger_has_no_fingerprint", func(t *testing.T) {
		s, _ := newStore(t)
		if got, err := s.DescriptionSeen(ctx, cursorAlpha, 7); err != nil || got != "" {
			t.Fatalf("DescriptionSeen = %q, %v; want empty", got, err)
		}
	})
	t.Run("OC-30_an_unreadable_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.db.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DescriptionSeen(ctx, cursorAlpha, 7); err == nil {
			t.Fatal("DescriptionSeen on a closed store succeeded, want an error")
		}
	})
}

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
			return tx.CreateTask(ctx, model.Task{ID: "o1", Project: otherProject, Title: FollowUpTitle + b.Summary,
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
