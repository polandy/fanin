package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// queueTasks adds the queued tasks q1, q2, q3 of alpha and the task o1 of another project.
func (e *env) queueTasks(t *testing.T) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{"q1", "q2", "q3"} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return tx.CreateTask(ctx, model.Task{ID: "o1", Project: "beta", Title: "o1", Shape: model.ShapePR})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMoveTask(t *testing.T) {
	t.Run("OA-55_a_queued_task_moves_and_logs_task_moved", func(t *testing.T) {
		e := newEnv(t)
		e.queueTasks(t)
		if err := e.svc.MoveTask(context.Background(), "q3", model.PlaceBefore, "q1"); err != nil {
			t.Fatal(err)
		}
		if got, want := e.task(t, "q3").Rank, e.task(t, "q1").Rank; got >= want {
			t.Errorf("q3 rank %d, want below q1's %d", got, want)
		}
		if d := cmp.Diff([]string{MoveDetail + "before q1"}, e.events(t, model.EventTaskMoved)); d != "" {
			t.Errorf("task_moved events (-want +got):\n%s", d)
		}
	})

	t.Run("OA-55_a_paused_task_moves_to_the_top", func(t *testing.T) {
		e := newEnv(t)
		e.queueTasks(t)
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "q2", model.TaskPaused, "")
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.MoveTask(context.Background(), "q2", model.PlaceTop, ""); err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{MoveDetail + "top"}, e.events(t, model.EventTaskMoved)); d != "" {
			t.Errorf("task_moved events (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name  string
		id    model.TaskID
		place model.Placement
		ref   model.TaskID
		want  error
	}{
		{"OA-55_a_running_task_is_refused", taskID, model.PlaceTop, "", ErrNotMovable},
		{"OA-55_a_reference_that_is_not_queued_is_refused", "q1", model.PlaceBefore, taskID, ErrNotMovable},
		{"OA-55_a_task_of_another_project_is_refused", "o1", model.PlaceBefore, "q1", ErrCrossProject},
		{"OA-55_a_reference_of_another_project_is_refused", "q1", model.PlaceAfter, "o1", ErrCrossProject},
		{"OA-55_an_unknown_task_is_not_found", unknown, model.PlaceTop, "", store.ErrNotFound},
		{"OA-55_an_unknown_reference_is_not_found", "q1", model.PlaceBefore, unknown, store.ErrNotFound},
		{"OA-55_an_unknown_placement_is_refused", "q1", "sideways", "", ErrInvalidPlacement},
		{"OA-55_before_needs_a_reference", "q1", model.PlaceBefore, "", ErrInvalidPlacement},
		{"OA-55_top_takes_no_reference", "q1", model.PlaceTop, "q2", ErrInvalidPlacement},
		{"OA-55_a_task_cannot_move_against_itself", "q1", model.PlaceAfter, "q1", ErrInvalidPlacement},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.queueTasks(t)
			before := map[model.TaskID]int64{}
			for _, id := range []model.TaskID{"q1", "q2", "q3", "o1"} {
				before[id] = e.task(t, id).Rank
			}
			if err := e.svc.MoveTask(context.Background(), tc.id, tc.place, tc.ref); !errors.Is(err, tc.want) {
				t.Errorf("MoveTask = %v, want %v", err, tc.want)
			}
			for id, r := range before {
				if got := e.task(t, id).Rank; got != r {
					t.Errorf("%s rank = %d, want the old %d", id, got, r)
				}
			}
			if got := e.events(t, model.EventTaskMoved); len(got) != 0 {
				t.Errorf("task_moved events %v, want none", got)
			}
		})
	}
}
