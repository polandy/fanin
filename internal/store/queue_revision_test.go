package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func queueRev(t *testing.T, s *Store, p string) int64 {
	t.Helper()
	rev, err := s.QueueRevision(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	return rev
}

func TestQueueRevision(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(ctx context.Context, tx *Tx) error
		bumps  bool
	}{
		{"OA-61_a_move_bumps_the_revision", func(ctx context.Context, tx *Tx) error {
			return tx.MoveTask(ctx, "t2", model.PlaceTop, "")
		}, true},
		{"OA-61_a_priority_change_bumps_the_revision", func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskPriority(ctx, "t1", model.PriorityHigh)
		}, true},
		{"OA-61_a_task_that_starts_bumps_the_revision", func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
		}, true},
		{"OA-61_a_new_queued_task_bumps_the_revision", func(ctx context.Context, tx *Tx) error {
			return tx.CreateTask(ctx, task("t9"))
		}, true},
		{"OA-61_a_change_of_a_running_task_leaves_it", func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "r1", model.TaskGating, "")
		}, false},
		{"OA-61_a_task_of_another_project_leaves_it", func(ctx context.Context, tx *Tx) error {
			o := task("o1")
			o.Project = "proj-b"
			return tx.CreateTask(ctx, o)
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newStore(t)
			createTasks(t, s, "t1", "t2", "t3", "r1")
			mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.SetTaskState(ctx, "r1", model.TaskRunning, "") })
			before := queueRev(t, s, project)
			mustTx(t, s, tc.change)
			if got := queueRev(t, s, project) > before; got != tc.bumps {
				t.Errorf("revision grew = %v, want %v", got, tc.bumps)
			}
		})
	}

	t.Run("OA-61_an_unknown_project_has_revision_0", func(t *testing.T) {
		s, _ := newStore(t)
		if got := queueRev(t, s, "nobody"); got != 0 {
			t.Errorf("revision = %d, want 0", got)
		}
	})

	t.Run("OA-61_the_queue_order_lists_queued_and_paused_tasks_by_rank", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "t1", "t2", "t3", "r1")
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "r1", model.TaskRunning, ""); err != nil {
				return err
			}
			if err := tx.SetTaskState(ctx, "t1", model.TaskPaused, ""); err != nil {
				return err
			}
			return tx.MoveTask(ctx, "t3", model.PlaceTop, "")
		})
		var got []model.TaskID
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			var err error
			got, err = tx.QueueOrder(ctx, project)
			return err
		})
		if d := cmp.Diff([]model.TaskID{"t3", "t1", "t2"}, got); d != "" {
			t.Errorf("QueueOrder (-want +got):\n%s", d)
		}
	})
}
