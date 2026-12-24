package store

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// SetTaskStateCause is SetTaskState into an owner wait: its task_state records why the task stops.
func (t *Tx) SetTaskStateCause(ctx context.Context, id model.TaskID, to model.TaskState, cause model.StopCause,
	detail string) error {
	return t.SetTaskStateAttrs(ctx, id, to, detail, model.Attrs{model.AttrStopCause: string(cause)})
}

// SetTaskStateAttrs is SetTaskState whose task_state carries attrs, such as model.AttrStopCause or
// model.AttrResume (OA-25, GH-53).
func (t *Tx) SetTaskStateAttrs(ctx context.Context, id model.TaskID, to model.TaskState, detail string,
	attrs model.Attrs) error {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	return t.setTaskState(ctx, task, task.Revision, to, detail, attrs)
}
