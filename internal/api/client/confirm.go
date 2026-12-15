package client

import (
	"context"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
)

// RequestGo calls POST /api/v1/tasks/{id}/go with the owner token: it stores a pending confirmation and changes
// nothing until the confirm token approves it (SCENARIOS OA-64).
func (c *Client) RequestGo(ctx context.Context, task string) (wire.Confirmation, error) {
	var out wire.Confirmation
	err := call("POST /api/v1/tasks/{id}/go", &out, func() (*http.Response, error) { return c.gen.PostTasksIdGo(ctx, task) })
	return out, err
}

// RequestCancel calls POST /api/v1/tasks/{id}/cancel with the owner token: a pending confirmation, as RequestGo.
func (c *Client) RequestCancel(ctx context.Context, task, replacement, reason string, cascade bool) (wire.Confirmation, error) {
	var out wire.Confirmation
	err := sendJSON("POST /api/v1/tasks/{id}/cancel", wire.CancelRequest{Reason: reason, Replacement: replacement, Cascade: cascade},
		&out, func(ct string, b io.Reader) (*http.Response, error) {
			return c.gen.PostTasksIdCancelWithBody(ctx, task, ct, b)
		})
	return out, err
}

// Confirmations calls GET /api/v1/confirmations: the pending go and cancel confirmations.
func (c *Client) Confirmations(ctx context.Context) (wire.Confirmations, error) {
	var out wire.Confirmations
	err := call("GET /api/v1/confirmations", &out, func() (*http.Response, error) { return c.gen.GetConfirmations(ctx) })
	return out, err
}

// Approve calls POST /api/v1/confirmations/{id}/approve; the client must hold the confirm token.
func (c *Client) Approve(ctx context.Context, id string) (wire.Ack, error) {
	return bare("POST /api/v1/confirmations/{id}/approve", func() (*http.Response, error) {
		return c.gen.PostConfirmationsIdApprove(ctx, id)
	})
}

// Deny calls POST /api/v1/confirmations/{id}/deny; the client must hold the confirm token.
func (c *Client) Deny(ctx context.Context, id string) (wire.Ack, error) {
	return bare("POST /api/v1/confirmations/{id}/deny", func() (*http.Response, error) {
		return c.gen.PostConfirmationsIdDeny(ctx, id)
	})
}
