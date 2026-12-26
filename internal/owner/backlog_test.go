package owner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func (e *env) backlog(t *testing.T, id model.TaskID) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: model.ShapePR,
			State: model.TaskBacklog})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPromoteBacklog(t *testing.T) {
	t.Run("CH-14_promote_moves_a_backlog_task_to_queued", func(t *testing.T) {
		e := newEnv(t)
		e.backlog(t, "b1")
		if err := e.svc.Promote(context.Background(), "b1", ""); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, "b1").State; got != model.TaskQueued {
			t.Errorf("state = %s, want %s", got, model.TaskQueued)
		}
	})
	t.Run("CH-14_promote_refuses_a_task_that_is_not_in_the_backlog", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{"t2": nil})
		err := e.svc.Promote(context.Background(), "t2", "")
		if !errors.Is(err, ErrNotBacklog) {
			t.Fatalf("err = %v, want ErrNotBacklog", err)
		}
	})
	t.Run("CH-15_a_backlog_task_is_dropped_by_cancel", func(t *testing.T) {
		e := newEnv(t)
		e.backlog(t, "b1")
		if err := e.svc.Cancel(context.Background(), "b1", "", "not worth it"); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, "b1").State; got != model.TaskCanceled {
			t.Errorf("state = %s, want %s", got, model.TaskCanceled)
		}
	})
	t.Run("CH-13_a_backlog_task_does_not_change_priority_or_expedite", func(t *testing.T) {
		e := newEnv(t)
		e.backlog(t, "b1")
		if err := e.svc.Expedite(context.Background(), "b1", "now"); !errors.Is(err, ErrNotExpeditable) {
			t.Errorf("expedite err = %v, want ErrNotExpeditable", err)
		}
	})
}

// see SCENARIOS WD-31
func TestRepairRefusesABacklogTask(t *testing.T) {
	t.Run("WD-31_a_repair_never_queues_a_backlog_task_with_an_open_episode", func(t *testing.T) {
		e := newEnv(t)
		e.backlog(t, "b1")
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventUndriven, Project: proj, TaskID: "b1",
				Detail: "no driver", Attrs: model.Attrs{model.AttrRepair: string(model.RepairResume),
					model.AttrTaskState: string(model.TaskBacklog)}})
			return err
		})
		_, err := e.svc.RepairUndriven(context.Background(), "b1")
		if !errors.Is(err, ErrHasDriver) || !strings.Contains(err.Error(), "fanin task promote b1") {
			t.Errorf("RepairUndriven = %v, want ErrHasDriver naming the promote", err)
		}
		if got := e.task(t, "b1").State; got != model.TaskBacklog {
			t.Errorf("state = %s, want %s", got, model.TaskBacklog)
		}
	})
}
