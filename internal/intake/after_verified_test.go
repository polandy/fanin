package intake

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

func TestAfterVerifiedIntake(t *testing.T) {
	t.Run("CH-64_enqueue_stores_the_verified_level_and_an_edit_replaces_it", func(t *testing.T) {
		_, st := newService(t)
		cfg := testConfig()
		cfg.Projects[0].PostMergeHook = "check" // a verified wait needs a hook
		svc := New(cfg, st)
		ctx := model.WithActor(context.Background(), model.ActorOwner)
		a := enqueueEditable(t, svc, ctx)
		b, err := svc.Enqueue(ctx, TaskRequest{Project: projGH, Task: editText, After: []model.TaskID{a.ID},
			AfterVerified: []model.TaskID{a.ID}})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		got, err := st.Task(ctx, b.ID)
		if err != nil || !slices.Equal(got.AfterVerified, []model.TaskID{a.ID}) {
			t.Fatalf("stored AfterVerified = %v, %v; want [%s]", got.AfterVerified, err, a.ID)
		}
		plain := []model.TaskID{a.ID}
		ed, err := svc.Edit(ctx, b.ID, EditRequest{After: &plain})
		if err != nil || !slices.Contains(ed.Fields, model.EditFieldAfter) || len(ed.Task.AfterVerified) != 0 {
			t.Fatalf("Edit back to plain = %+v, %v; want the after field changed and no verified edge", ed, err)
		}
		ed, err = svc.Edit(ctx, b.ID, EditRequest{After: &plain, AfterVerified: []model.TaskID{a.ID, "not-listed"}})
		if err != nil || !slices.Equal(ed.Task.AfterVerified, []model.TaskID{a.ID}) {
			t.Fatalf("Edit to verified = %+v, %v; want [%s] and the unlisted ID dropped", ed.Task.AfterVerified, err, a.ID)
		}
	})
}
