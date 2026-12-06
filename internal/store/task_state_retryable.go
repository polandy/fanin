package store

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// SetTaskStateRetryable is SetTaskState whose task_state carries model.AttrRetryable when retryable is set: a retry
// can clear the cause of the wait (OA-25).
func (t *Tx) SetTaskStateRetryable(ctx context.Context, id model.TaskID, to model.TaskState, detail string,
	retryable bool) error {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	return t.setTaskState(ctx, task, task.Revision, to, detail, retryable)
}
