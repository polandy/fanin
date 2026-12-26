package ownermcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/wire"
)

// TaskEditInput is the input of fanin_task_edit; a field left out keeps its value.
type TaskEditInput struct {
	Task     string    `json:"task" jsonschema:"task id of a queued task that never started"`
	Text     *string   `json:"text,omitempty" jsonschema:"the new task text"`
	Title    *string   `json:"title,omitempty" jsonschema:"the new title"`
	Model    *string   `json:"model,omitempty" jsonschema:"the new owner model"`
	Priority *string   `json:"priority,omitempty" jsonschema:"high, normal or low"`
	After    *[]string `json:"after,omitempty" jsonschema:"the task ids it waits on, with an optional level: <id>@started, <id>@merged (the default) or <id>@verified; an empty list drops all waits"`
}

// taskEdit runs fanin_task_edit: it sends only the given fields (SCENARIOS IN-7).
func (s *server) taskEdit(ctx context.Context, _ *mcp.CallToolRequest, in TaskEditInput) (*mcp.CallToolResult, any,
	error) {
	if in.Task == "" {
		return failText("%s needs task; pass the id of the task to edit", ToolTaskEdit), nil, nil
	}
	ed, err := s.c.EditTask(ctx, in.Task, wire.EditTaskRequest{Task: in.Text, Title: in.Title, Model: in.Model,
		Priority: in.Priority, After: in.After})
	if err != nil {
		return s.fail(ToolTaskEdit+" "+in.Task, err), nil, nil
	}
	return jsonResult(ToolTaskEdit, ed)
}
