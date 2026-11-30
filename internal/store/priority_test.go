package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestTaskPriority(t *testing.T) {
	ctx := context.Background()
	t.Run("CH-6_a_task_without_a_priority_is_normal", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		if got, err := s.Task(ctx, "t1"); err != nil || got.Priority != model.PriorityNormal {
			t.Errorf("priority = %q %v, want %q", got.Priority, err, model.PriorityNormal)
		}
	})
	t.Run("OA-20_set_priority_writes_the_row_and_its_revision", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskPriority(ctx, "t1", model.PriorityHigh)
		})
		got, err := s.Task(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Priority != model.PriorityHigh || got.Revision != model.FirstRevision+1 {
			t.Errorf("priority %q revision %d, want %q at %d", got.Priority, got.Revision, model.PriorityHigh,
				model.FirstRevision+1)
		}
	})
	for _, tc := range []struct {
		name     string
		id       model.TaskID
		priority model.Priority
		want     error
	}{
		{"OA-20_unknown_priority_is_refused", "t1", unknownValue, model.ErrUnknownValue},
		{"OA-20_unknown_task_is_not_found", "t-unknown", model.PriorityHigh, ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
				return tx.SetTaskPriority(ctx, tc.id, tc.priority)
			})
			if !errors.Is(err, tc.want) {
				t.Errorf("SetTaskPriority = %v, want %v", err, tc.want)
			}
			if got, err := s.Task(ctx, "t1"); err != nil || got.Priority != model.PriorityNormal {
				t.Errorf("t1 priority = %q %v, want it unchanged", got.Priority, err)
			}
		})
	}
}
