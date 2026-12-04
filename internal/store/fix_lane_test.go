package store

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestSetTaskFixLane(t *testing.T) {
	ctx := context.Background()
	for _, owner := range []bool{false, true} {
		t.Run("OA-32_marks_the_lane_and_keeps_or_sets_the_owner_flag", func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskFixLane(ctx, "t1", owner) })
			got, err := s.Task(ctx, "t1")
			if err != nil {
				t.Fatal(err)
			}
			if !got.FixLane || got.OwnerTask != owner || got.Revision != model.FirstRevision+1 {
				t.Errorf("lane %v owner %v revision %d, want lane true owner %v at %d", got.FixLane, got.OwnerTask,
					got.Revision, owner, model.FirstRevision+1)
			}
		})
	}
	t.Run("OA-32_an_owner_task_stays_an_owner_task", func(t *testing.T) {
		s, _ := newStore(t)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "t1", Project: "alpha", Title: "x", Shape: model.ShapePR,
				OwnerTask: true})
		})
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskFixLane(ctx, "t1", false) })
		if got, err := s.Task(ctx, "t1"); err != nil || !got.OwnerTask || !got.FixLane {
			t.Errorf("owner %v lane %v %v, want both", got.OwnerTask, got.FixLane, err)
		}
	})
	t.Run("OA-32_unknown_task_is_not_found", func(t *testing.T) {
		s, _ := newStore(t)
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.SetTaskFixLane(ctx, "nope", true) })
		if !errors.Is(err, ErrNotFound) {
			t.Errorf("SetTaskFixLane = %v, want %v", err, ErrNotFound)
		}
	})
}
