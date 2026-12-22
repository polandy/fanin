package store

import (
	"context"
	"errors"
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
			blocker("B1", model.BlockerMustFix, model.BlockerOpen), blocker("B2", model.BlockerFollowUp, model.BlockerOpen)})
		var ids []model.TaskID
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			var err error
			ids, err = tx.SaveBlockers(ctx, parent, 7, out.Ledger, out.FollowUps, out.Progress)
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
	t.Run("OC-70_a_follow_up_waits_after_its_source_task", func(t *testing.T) {
		s, _ := newStore(t)
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{blocker("B2", model.BlockerFollowUp, model.BlockerOpen)})
		var ids []model.TaskID
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.CreateTask(ctx, parent); err != nil {
				return err
			}
			var err error
			ids, err = tx.SaveBlockers(ctx, parent, 7, out.Ledger, out.FollowUps, out.Progress)
			return err
		})
		task, err := s.Task(ctx, ids[0])
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff([]model.TaskID{parent.ID}, task.After); diff != "" {
			t.Errorf("After (-want +got):\n%s", diff)
		}
		if !FollowUpOf(task, parent.ID) || FollowUpOf(task, "t9") {
			t.Errorf("FollowUpOf(%+v) does not name %s alone", task, parent.ID)
		}
	})
	t.Run("OC-70_a_rolled_back_save_leaves_neither_ledger_nor_task", func(t *testing.T) {
		s, _ := newStore(t)
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{blocker("B2", model.BlockerFollowUp, model.BlockerOpen)})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, parent) })
		failed := errors.New("rolled back")
		var ids []model.TaskID
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			var err error
			if ids, err = tx.SaveBlockers(ctx, parent, 7, out.Ledger, out.FollowUps, out.Progress); err != nil {
				return err
			}
			return failed
		})
		if !errors.Is(err, failed) || len(ids) != 1 {
			t.Fatalf("Transition = %v with %v, want the rollback after one follow-up", err, ids)
		}
		if got, _, err := s.BlockerLedger(ctx, cursorAlpha, 7); err != nil || len(got) != 0 {
			t.Errorf("ledger = %+v, %v; want none", got, err)
		}
		if _, err := s.Task(ctx, ids[0]); !errors.Is(err, ErrNotFound) {
			t.Errorf("Task = %v, want ErrNotFound", err)
		}
	})
	t.Run("OC-28_a_failed_save_leaves_neither_ledger_nor_task", func(t *testing.T) {
		s, _ := newStore(t)
		out := ledger.Apply(nil, model.BlockerProgress{}, []model.Blocker{blocker("B2", model.BlockerFollowUp, model.BlockerOpen)})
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
