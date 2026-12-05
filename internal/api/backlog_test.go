package api

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestSnapshotBacklog(t *testing.T) {
	t.Run("CH-16_the_snapshot_lists_a_backlog_task_apart_from_next_and_attention", func(t *testing.T) {
		e := newEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			for _, task := range []model.Task{
				{ID: "b1", Title: "an idea", State: model.TaskBacklog},
				{ID: "q1", Title: "real work"},
			} {
				task.Project, task.Shape = projAlpha, model.ShapePR
				if err := tx.CreateTask(ctx, task); err != nil {
					return err
				}
			}
			return nil
		})
		snap := snapshot(t, e)
		var got wire.Task
		for _, tk := range snap.Tasks {
			if tk.ID == "b1" {
				got = tk
			}
		}
		if got.State != string(model.TaskBacklog) || got.Stage != wire.StageBacklog || got.Attention != nil || got.Waiting != nil {
			t.Errorf("b1 = state %q stage %q attention %+v waiting %+v, want backlog, backlog, none, none",
				got.State, got.Stage, got.Attention, got.Waiting)
		}
		b := boardOf(t, snap, projAlpha)
		if len(b.Backlog) != 1 || b.Backlog[0].ID != "b1" || b.Backlog[0].Reason != "" {
			t.Errorf("board backlog = %+v, want b1 without a waiting reason", b.Backlog)
		}
		for _, list := range [][]wire.BoardTask{b.Next, b.Waiting} {
			for _, tk := range list {
				if tk.ID == "b1" {
					t.Errorf("b1 listed in %+v, want the backlog only", list)
				}
			}
		}
	})
}
