package api

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// see SCENARIOS OB-30
func TestSnapshotStateSince(t *testing.T) {
	t.Run("OB-30_the_snapshot_task_carries_state_since", func(t *testing.T) {
		e := newEnv(t)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.CreateTask(ctx, model.Task{ID: "a1", Project: projAlpha, Title: "t", Shape: model.ShapePR})
		})
		e.clk.Advance(3 * time.Hour)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "a1", model.TaskRunning, "")
		})
		e.clk.Advance(time.Hour)
		e.tx(t, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskPriority(ctx, "a1", model.PriorityHigh)
		})
		snap := snapshot(t, e)
		for _, task := range snap.Tasks {
			if task.ID != "a1" {
				continue
			}
			if want := t0.Add(3 * time.Hour); !task.StateSince.Equal(want) {
				t.Errorf("state_since = %v, want %v (the priority write at %v does not move it)", task.StateSince, want, task.UpdatedAt)
			}
			return
		}
		t.Fatalf("the snapshot lists no task a1: %+v", snap.Tasks)
	})
}
