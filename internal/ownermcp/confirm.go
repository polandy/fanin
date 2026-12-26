package ownermcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
)

// pendingResult names the pending confirmation and says that only the owner approves it (SCENARIOS OA-78).
func pendingResult(c wire.Confirmation) *mcp.CallToolResult {
	return textResult(client.PendingLine(c) + "; tell the owner: only they approve it, with fanin confirm " + c.ID +
		" or Approve in the web UI; no MCP tool can approve it")
}

func (s *server) cancel(ctx context.Context, _ *mcp.CallToolRequest, in CancelInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolCancel), nil, nil
	}
	if res := confirmed(ToolCancel, "cancel task "+in.Task, in.Confirm); res != nil {
		return res, nil, nil
	}
	c, err := s.c.RequestCancelAs(ctx, in.Task, wire.CancelRequest{
		Reason: in.Reason, Replacement: in.Replacement, Cascade: in.Cascade, Origin: client.OriginMCP})
	if err != nil {
		return s.fail(ToolCancel+" "+in.Task, err), nil, nil
	}
	return pendingResult(c), nil, nil
}

func (s *server) goTask(ctx context.Context, _ *mcp.CallToolRequest, in ConfirmedTaskInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolGo), nil, nil
	}
	if res := confirmed(ToolGo, "release task "+in.Task+" for merge", in.Confirm); res != nil {
		return res, nil, nil
	}
	c, err := s.c.RequestGoAs(ctx, in.Task, wire.GoRequest{Origin: client.OriginMCP})
	if err != nil {
		return s.fail(ToolGo+" "+in.Task, err), nil, nil
	}
	return pendingResult(c), nil, nil
}
