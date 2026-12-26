// Package queuemcp is the queue-tier MCP server: one tool, fanin_task_add, which calls POST /api/v1/tasks with the
// queue token. Its client interface has no other method, so no other command route can be called.
package queuemcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// ToolTaskAdd is the only tool of the server.
const ToolTaskAdd = "fanin_task_add"

// ServerName is the implementation name the server announces.
const ServerName = "fanin-queue"

// Adder is the only client surface of the server: the queue route of the daemon API.
type Adder interface {
	AddTask(ctx context.Context, req wire.TaskRequest) (wire.Task, error)
}

var _ Adder = (*client.Client)(nil)

// TaskAddInput is the input of fanin_task_add: the queue-safe part of the body of POST /api/v1/tasks.
type TaskAddInput struct {
	Project  string   `json:"project" jsonschema:"project name from the config"`
	Task     string   `json:"task,omitempty" jsonschema:"the task text; exactly one of task, analyze or plan is required"`
	Analyze  string   `json:"analyze,omitempty" jsonschema:"a question to analyze instead of a change"`
	Plan     string   `json:"plan,omitempty" jsonschema:"a goal to split into tasks instead of a change"`
	Priority string   `json:"priority,omitempty" jsonschema:"high or normal; default normal"`
	After    []string `json:"after,omitempty" jsonschema:"ids of tasks that must finish first; <id>@started waits only for the start of that task, <id>@verified also for its post-merge hook"`
	Model    string   `json:"model,omitempty" jsonschema:"model override"`
	// AllowedPaths is the task's file scope; a task text without one is refused unless the project has a default.
	AllowedPaths []string `json:"allowed_paths,omitempty" jsonschema:"repo-relative paths or globs the task may change"`
}

type server struct {
	a       Adder
	baseURL string
}

// New returns the queue-tier server. With a nil a (no queue token) it lists no tool. A failed call is a tool error.
func New(a Adder, baseURL, version string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: version}, nil)
	faninmcp.RejectUnknownArguments(srv)
	if a == nil {
		return srv
	}
	s := &server{a: a, baseURL: baseURL}
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolTaskAdd,
		Description: "Queue a new task in a project: project plus exactly one of task, analyze or plan. A task needs allowed_paths, lines naming its tests and docs and a 'Recommended model:' line, else it is refused with the findings. Answers with the queued task. Uses the queue token only.",
	}, "Queue a task", false, false), s.taskAdd)
	return srv
}

func (s *server) taskAdd(ctx context.Context, _ *mcp.CallToolRequest, in TaskAddInput) (*mcp.CallToolResult, any, error) {
	shapes := 0
	for _, v := range []string{in.Task, in.Analyze, in.Plan} {
		if v != "" {
			shapes++
		}
	}
	if in.Project == "" || shapes == 0 {
		return failText("%s needs project and one of task, analyze or plan; pass them", ToolTaskAdd), nil, nil
	}
	if shapes > 1 {
		return failText("%s takes only one of task, analyze or plan; pass one", ToolTaskAdd), nil, nil
	}
	t, err := s.a.AddTask(ctx, wire.TaskRequest{Project: in.Project, Task: in.Task, Analyze: in.Analyze, Plan: in.Plan,
		Priority: in.Priority, After: in.After, Model: in.Model,
		AllowedPaths: in.AllowedPaths})
	if err != nil {
		var apiErr *client.Error
		if errors.As(err, &apiErr) {
			return failText("%s: %v", ToolTaskAdd, err), nil, nil
		}
		return failText("%s: cannot reach fanind at %s: %v; start the daemon or fix FANIN_URL", ToolTaskAdd, s.baseURL, err), nil, nil
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return failText("%s: encode the answer: %v", ToolTaskAdd, err), nil, nil
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}, nil, nil
}

func failText(format string, a ...any) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf(format, a...)}}}
}
