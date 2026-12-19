package owner

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestCancelReplacementKeepsVerified(t *testing.T) {
	t.Run("CH-64_a_verified_wait_follows_the_replacement_and_a_plain_one_stays_plain", func(t *testing.T) {
		e := newEnv(t)
		e.queue(t, map[model.TaskID][]model.TaskID{replID: nil})
		if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
			for _, tk := range []model.Task{
				{ID: "t2", Project: proj, Title: "t2", Shape: model.ShapePR, After: []model.TaskID{taskID},
					AfterVerified: []model.TaskID{taskID}},
				{ID: "t3", Project: proj, Title: "t3", Shape: model.ShapePR, After: []model.TaskID{taskID}},
				{ID: "t4", Project: proj, Title: "t4", Shape: model.ShapePR, After: []model.TaskID{taskID, replID},
					AfterVerified: []model.TaskID{taskID}},
			} {
				if err := tx.CreateTask(ctx, tk); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(context.Background(), taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		for id, want := range map[model.TaskID][]model.TaskID{"t2": {replID}, "t3": nil, "t4": {replID}} {
			if got := e.task(t, id).AfterVerified; !slices.Equal(got, want) {
				t.Errorf("verified waits of %s = %v, want %v", id, got, want)
			}
		}
	})
}
