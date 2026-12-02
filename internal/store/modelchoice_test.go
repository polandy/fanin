package store

import (
	"context"
	"errors"
	"testing"
)

// TestTaskModelChoice covers SCENARIOS MC-5: the chosen model and its rule are stored on the task row and survive
// a read.
func TestTaskModelChoice(t *testing.T) {
	ctx := context.Background()
	t.Run("MC-5_set_writes_model_rule_and_revision", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskModelChoice(ctx, "t1", "opus", "label:risky")
		})
		got, err := s.Task(ctx, "t1")
		if err != nil || got.ChosenModel != "opus" || got.ModelRule != "label:risky" || got.Model() != "opus" {
			t.Errorf("task = %+v, %v; want opus by label:risky", got, err)
		}
	})
	t.Run("MC-5_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskModelChoice(ctx, "nope", "opus", "flag")
		})
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("SetTaskModelChoice = %v, want ErrNotFound", err)
		}
	})
}
