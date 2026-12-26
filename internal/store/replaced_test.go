package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS SP-42
func TestCanceledFor(t *testing.T) {
	const (
		broken = model.TaskID("broken")
		lone   = model.TaskID("lone")
		heir   = model.TaskID("heir")
		heir2  = model.TaskID("heir2")
	)
	t.Run("SP-42_the_canceled_tasks_of_every_chain_that_ends_in_the_task", func(t *testing.T) {
		s, _ := newStore(t)
		ctx := context.Background()
		mustTx(t, s, func(ctx context.Context, tx *Tx) error {
			for _, id := range []model.TaskID{"a", "b", "c", broken, "d", lone, heir, heir2} {
				if err := tx.CreateTask(ctx, task(string(id))); err != nil {
					return err
				}
			}
			for _, k := range []struct {
				id, by model.TaskID
				state  model.TaskState
			}{
				{"a", broken, model.TaskCanceled}, {broken, heir, model.TaskFailed}, {"b", heir, model.TaskCanceled},
				{"c", "b", model.TaskCanceled}, {"d", heir2, model.TaskCanceled},
			} {
				if err := kill(ctx, tx, k.id, k.state, k.by); err != nil {
					return err
				}
			}
			return tx.SetTaskState(ctx, lone, model.TaskCanceled, "")
		})
		for by, want := range map[model.TaskID][]model.TaskID{heir: {"a", "b", "c"}, heir2: {"d"}, lone: nil} {
			tasks, err := s.CanceledFor(ctx, by)
			if err != nil {
				t.Fatalf("CanceledFor(%s): %v", by, err)
			}
			var got []model.TaskID
			for _, tk := range tasks {
				got = append(got, tk.ID)
			}
			if d := cmp.Diff(want, got); d != "" {
				t.Errorf("CanceledFor(%s) (-want +got):\n%s", by, d)
			}
		}
	})
	t.Run("SP-42_a_closed_store_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CanceledFor(context.Background(), heir); err == nil {
			t.Error("CanceledFor on a closed store succeeded")
		}
	})
}
