package owner

import (
	"context"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// intervene logs an owner_intervened event of kind for task in the command's transaction (SCENARIOS OA-52).
func intervene(ctx context.Context, tx *store.Tx, project string, task model.TaskID, kind string) error {
	_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventOwnerIntervened, Project: project, TaskID: task,
		Attrs: model.Attrs{model.AttrKind: kind}})
	return err
}

// interveneTask is intervene for a task whose project is read from the store.
func interveneTask(ctx context.Context, tx *store.Tx, id model.TaskID, kind string) error {
	task, err := tx.Task(ctx, id)
	if err != nil {
		return err
	}
	return intervene(ctx, tx, task.Project, id, kind)
}

// holdOf reads the active hold id; ok is false when there is none.
func holdOf(ctx context.Context, tx *store.Tx, id string) (hold model.Hold, ok bool, err error) {
	holds, err := tx.AllHolds(ctx)
	if err != nil {
		return model.Hold{}, false, err
	}
	for _, h := range holds {
		if h.ID == id {
			return h, true, nil
		}
	}
	return model.Hold{}, false, nil
}
