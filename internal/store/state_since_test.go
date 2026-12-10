package store

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OB-30
func TestTaskStateSince(t *testing.T) {
	t.Run("OB-30_state_since_moves_with_the_state_only", func(t *testing.T) {
		s, clk := newStore(t)
		ctx := context.Background()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.CreateTask(ctx, task("t1")) })
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskPriority(ctx, "t1", model.PriorityHigh)
		})
		got, err := s.Task(ctx, "t1")
		if err != nil {
			t.Fatal(err)
		}
		if !got.StateSince.Equal(t0) || !got.UpdatedAt.Equal(t0.Add(time.Minute)) {
			t.Errorf("after a priority write: state_since %v, updated_at %v; want %v and %v", got.StateSince, got.UpdatedAt,
				t0, t0.Add(time.Minute))
		}
		clk.Advance(time.Minute)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			return tx.SetTaskState(ctx, "t1", model.TaskRunning, "")
		})
		if got, err = s.Task(ctx, "t1"); err != nil {
			t.Fatal(err)
		}
		if want := t0.Add(2 * time.Minute); !got.StateSince.Equal(want) {
			t.Errorf("after the state change: state_since %v, want %v", got.StateSince, want)
		}
	})

	t.Run("OB-30_the_oldest_state_since_per_project_and_state", func(t *testing.T) {
		s, clk := newStore(t)
		ctx := context.Background()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, id := range []model.TaskID{"t1", "t2", "t3"} {
				if err := tx.CreateTask(ctx, task(string(id))); err != nil {
					return err
				}
			}
			return nil
		})
		clk.Advance(time.Hour)
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			if err := tx.SetTaskState(ctx, "t3", model.TaskRunning, ""); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, "t3", model.TaskDone, "")
		})
		d, err := s.MetricsData(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(d.StateSince) != 1 || d.StateSince[0] != (StateSince{Project: project, State: string(model.TaskQueued), Since: t0}) {
			t.Errorf("state since = %+v, want the queued tasks since %v and no done one", d.StateSince, t0)
		}
	})
}
