package ownermcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// WhyInput is the input of fanin_why.
type WhyInput struct {
	Task string `json:"task" jsonschema:"task id"`
}

// why is the handler of fanin_why (SCENARIOS ST-7).
func (s *server) why(ctx context.Context, _ *mcp.CallToolRequest, in WhyInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolWhy), nil, nil
	}
	w, err := s.c.Why(ctx, in.Task)
	if err != nil {
		return s.fail(ToolWhy+" "+in.Task, err), nil, nil
	}
	return jsonResult(ToolWhy, w)
}
