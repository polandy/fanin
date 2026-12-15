// Package apimcp is the read-only MCP server: each tool is one daemon API client read call and its JSON answer.
// It holds no logic and no token, and its client interface has no write method.
package apimcp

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

// Tool names of the read-only server.
const (
	ToolStatus    = "fanin_status"
	ToolTasks     = "fanin_tasks"
	ToolTask      = "fanin_task"
	ToolRuns      = "fanin_runs"
	ToolEvents    = "fanin_events"
	ToolQuestions = "fanin_questions"
	ToolHosts     = "fanin_hosts"
)

// ServerName is the implementation name the server announces.
const ServerName = "fanin-api"

// Reader is the only client surface of the server: the read calls of the daemon API. A write method is not part of
// it, so a write tool does not compile.
type Reader interface {
	Snapshot(ctx context.Context) (wire.Snapshot, error)
	OpenTasks(ctx context.Context, q client.OpenTasksQuery) (wire.Tasks, error)
	Task(ctx context.Context, task string) (wire.TaskDetail, error)
	TaskRuns(ctx context.Context, task string) (wire.Runs, error)
	Run(ctx context.Context, id string) (wire.Run, error)
	EventLog(ctx context.Context, q client.EventLogQuery) (wire.EventLog, error)
	QuestionsFor(ctx context.Context, project, task string) (wire.Questions, error)
}

var _ Reader = (*client.Client)(nil)

// NoInput is the input of a tool without arguments.
type NoInput struct{}

// TasksInput is the input of fanin_tasks; it mirrors the query of GET /api/v1/tasks.
type TasksInput struct {
	Project string `json:"project,omitempty" jsonschema:"limit the answer to one project; default all projects"`
	Status  string `json:"status,omitempty" jsonschema:"limit the answer to tasks in this state"`
	Limit   int    `json:"limit,omitempty" jsonschema:"most tasks to answer; 0 is the server default"`
}

// TaskInput is the input of fanin_task.
type TaskInput struct {
	Task string `json:"task" jsonschema:"task id, open or closed"`
}

// RunsInput is the input of fanin_runs: the runs of a task, or one run by its id.
type RunsInput struct {
	Task string `json:"task,omitempty" jsonschema:"task id: list its runs; give this or run"`
	Run  string `json:"run,omitempty" jsonschema:"run id: answer that one run; give this or task"`
}

// EventsInput is the input of fanin_events; it mirrors the query of GET /api/v1/events/log.
type EventsInput struct {
	After   string `json:"after,omitempty" jsonschema:"cursor: the next_cursor of the previous page; empty starts at the oldest"`
	Type    string `json:"type,omitempty" jsonschema:"only events of this type"`
	Task    string `json:"task,omitempty" jsonschema:"only events of this task"`
	Project string `json:"project,omitempty" jsonschema:"only events of this project"`
	Limit   int    `json:"limit,omitempty" jsonschema:"most events per page; 0 is the server default"`
}

// QuestionsInput is the input of fanin_questions.
type QuestionsInput struct {
	Project string `json:"project,omitempty" jsonschema:"limit the answer to one project"`
	Task    string `json:"task,omitempty" jsonschema:"limit the answer to one task"`
}

type server struct {
	r       Reader
	baseURL string
}

// New returns the read-only MCP server. Every tool is one read call on r against the daemon at baseURL; a failed
// call is a tool error, never a success message.
func New(r Reader, baseURL, version string) *mcp.Server {
	s := &server{r: r, baseURL: baseURL}
	srv := mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: version}, nil)
	faninmcp.RejectUnknownArguments(srv)
	add(srv, ToolStatus, "Status", "The snapshot of what is open: tasks, runs, questions, holds, locks, hosts and the newest events, as JSON.", s.status)
	add(srv, ToolTasks, "Open tasks", "List the open tasks, filtered by project and status, as JSON.", s.tasks)
	add(srv, ToolTask, "One task", "One task, open or closed, with its runs, questions, verdicts and events, as JSON.", s.task)
	add(srv, ToolRuns, "Runs", "The runs of a task (task) or one run (run), as JSON.", s.runs)
	add(srv, ToolEvents, "Event log", "One page of the event log, oldest first, filtered by type, task and project; pass next_cursor as after for the next page.", s.events)
	add(srv, ToolQuestions, "Open questions", "List the open owner questions with their options and the recommended one, optionally of one project or task.", s.questions)
	add(srv, ToolHosts, "Worker hosts", "The worker hosts with their agents, as JSON; empty when the daemon has no fleet view.", s.hosts)
	return srv
}

func add[In any](srv *mcp.Server, name, title, desc string, h mcp.ToolHandlerFor[In, any]) {
	mcp.AddTool(srv, faninmcp.ReadOnlyTool(&mcp.Tool{Name: name, Description: desc}, title), h)
}

func (s *server) status(ctx context.Context, _ *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, any, error) {
	snap, err := s.r.Snapshot(ctx)
	return s.answer(ToolStatus, snap, err)
}

func (s *server) tasks(ctx context.Context, _ *mcp.CallToolRequest, in TasksInput) (*mcp.CallToolResult, any, error) {
	ts, err := s.r.OpenTasks(ctx, client.OpenTasksQuery{Project: in.Project, Status: in.Status, Limit: in.Limit})
	return s.answer(ToolTasks, ts, err)
}

func (s *server) task(ctx context.Context, _ *mcp.CallToolRequest, in TaskInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolTask), nil, nil
	}
	d, err := s.r.Task(ctx, in.Task)
	return s.answer(ToolTask+" "+in.Task, d, err)
}

func (s *server) runs(ctx context.Context, _ *mcp.CallToolRequest, in RunsInput) (*mcp.CallToolResult, any, error) {
	switch {
	case in.Task != "" && in.Run != "":
		return failText("%s takes task or run, not both; pass one", ToolRuns), nil, nil
	case in.Run != "":
		r, err := s.r.Run(ctx, in.Run)
		return s.answer(ToolRuns+" "+in.Run, r, err)
	case in.Task != "":
		rs, err := s.r.TaskRuns(ctx, in.Task)
		return s.answer(ToolRuns+" "+in.Task, rs, err)
	}
	return failText("%s needs a task or a run; pass one id", ToolRuns), nil, nil
}

func (s *server) events(ctx context.Context, _ *mcp.CallToolRequest, in EventsInput) (*mcp.CallToolResult, any, error) {
	log, err := s.r.EventLog(ctx, client.EventLogQuery{After: in.After, Type: in.Type, Task: in.Task, Project: in.Project,
		Limit: in.Limit})
	return s.answer(ToolEvents, log, err)
}

func (s *server) questions(ctx context.Context, _ *mcp.CallToolRequest, in QuestionsInput) (*mcp.CallToolResult, any, error) {
	qs, err := s.r.QuestionsFor(ctx, in.Project, in.Task)
	return s.answer(ToolQuestions, qs, err)
}

func (s *server) hosts(ctx context.Context, _ *mcp.CallToolRequest, _ NoInput) (*mcp.CallToolResult, any, error) {
	snap, err := s.r.Snapshot(ctx)
	hosts := snap.Hosts
	if hosts == nil {
		hosts = []wire.Host{}
	}
	return s.answer(ToolHosts, hosts, err)
}

// answer is the JSON result of a read call, or the tool error of its failure.
func (s *server) answer(what string, v any, err error) (*mcp.CallToolResult, any, error) {
	if err != nil {
		return s.fail(what, err), nil, nil
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return failText("%s: encode the answer: %v", what, err), nil, nil
	}
	return textResult(string(b)), nil, nil
}

// fail turns a failed daemon call into a tool error that names the call, the cause and, for a connection failure,
// the daemon URL.
func (s *server) fail(what string, err error) *mcp.CallToolResult {
	var apiErr *client.Error
	if errors.As(err, &apiErr) {
		return failText("%s: %v", what, err)
	}
	return failText("%s: cannot reach fanind at %s: %v; start the daemon or fix FANIN_URL", what, s.baseURL, err)
}

func failText(format string, a ...any) *mcp.CallToolResult {
	res := textResult(fmt.Sprintf(format, a...))
	res.IsError = true
	return res
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
