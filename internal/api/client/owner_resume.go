package client

import (
	"context"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
)

// ResumeTask calls POST /api/v1/tasks/{id}/resume with the owner's reason.
func (c *Client) ResumeTask(ctx context.Context, task, reason string) (wire.Ack, error) {
	return c.ResumeTaskNote(ctx, task, reason, nil)
}

// ResumeTaskNote is ResumeTask that also hands note, if set, to the task's next run.
func (c *Client) ResumeTaskNote(ctx context.Context, task, reason string, note *string) (wire.Ack, error) {
	return ack("POST /api/v1/tasks/{id}/resume", wire.ReasonRequest{Reason: reason, Note: note},
		func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdResumeWithBody(ctx, task, ct, b)
		})
}
