package store

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// SetTaskStateRetryable is SetTaskState whose task_state carries model.AttrRetryable when retryable is set: a retry
// can clear the cause of the wait (OA-25).
func (t *Tx) SetTaskStateRetryable(ctx context.Context, id model.TaskID, to model.TaskState, detail string,
	retryable bool) error {
	var attrs model.Attrs
	if retryable {
		attrs = model.Attrs{model.AttrRetryable: model.AttrTrue}
	}
	return t.SetTaskStateAttrs(ctx, id, to, detail, attrs)
}

// SetTaskStateAttrs is SetTaskState whose task_state carries attrs, such as model.AttrRetryable or
// model.AttrResume (OA-25, GH-53).
func (t *Tx) SetTaskStateAttrs(ctx context.Context, id model.TaskID, to model.TaskState, detail string,
	attrs model.Attrs) error {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	return t.setTaskState(ctx, task, task.Revision, to, detail, attrs)
}
