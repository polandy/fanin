package client

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
)

// Origins a caller sends with a go or cancel request.
const (
	originAPI = "api"
	// OriginCLI is the origin of fanin go and fanin task cancel.
	OriginCLI = "cli"
	// OriginMCP is the origin of the owner MCP tools.
	OriginMCP = "mcp"
)

// RequestGo asks for a go with origin api (SCENARIOS OA-68); RequestGoAs names the origin.
func (c *Client) RequestGo(ctx context.Context, task string) (wire.Confirmation, error) {
	return c.RequestGoAs(ctx, task, wire.GoRequest{Origin: originAPI})
}

// RequestGoAs calls POST /api/v1/tasks/{id}/go with the owner token and req as body: it stores a pending
// confirmation and changes nothing until the confirm token approves it (SCENARIOS OA-68, UT-6).
func (c *Client) RequestGoAs(ctx context.Context, task string, req wire.GoRequest) (wire.Confirmation, error) {
	var out wire.Confirmation
	err := sendJSON("POST /api/v1/tasks/{id}/go", req, &out, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostTasksIdGoWithBody(ctx, task, ct, b)
	})
	return out, err
}

// RequestCancel asks for a cancel with origin api; RequestCancelAs names the origin.
func (c *Client) RequestCancel(ctx context.Context, task, replacement, reason string, cascade bool) (wire.Confirmation, error) {
	return c.RequestCancelAs(ctx, task,
		wire.CancelRequest{Reason: reason, Replacement: replacement, Cascade: cascade, Origin: originAPI})
}

// RequestCancelAs calls POST /api/v1/tasks/{id}/cancel with req as body: a pending confirmation, as RequestGoAs.
func (c *Client) RequestCancelAs(ctx context.Context, task string, req wire.CancelRequest) (wire.Confirmation, error) {
	var out wire.Confirmation
	err := sendJSON("POST /api/v1/tasks/{id}/cancel", req, &out, func(ct string, b io.Reader) (*http.Response, error) {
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

// PendingLine is the one line that names a pending confirmation: "<task>: <action> waits for the owner's confirmation
// <id> until <expiry>". The CLI and the owner MCP print it the same way (SCENARIOS OA-78).
func PendingLine(c wire.Confirmation) string {
	return c.Task + ": " + c.Action + " waits for the owner's confirmation " + c.ID + " until " +
		c.ExpiresAt.UTC().Format(time.RFC3339)
}
