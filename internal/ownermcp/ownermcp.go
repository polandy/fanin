// Package ownermcp is the owner's MCP server: an agent session answers questions, releases tasks and reads the
// status through the same daemon API client the fanin CLI uses.
package ownermcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/polandy/fanin/internal/api/client"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// Tool names of the owner server.
const (
	ToolQuestions = "fanin_questions"
	ToolAnswer    = "fanin_answer"
	ToolGo        = "fanin_go"
	ToolStatus    = "fanin_status"
	ToolResume    = "fanin_resume"
	ToolRelease   = "fanin_release"
	ToolPriority  = "fanin_priority"
	ToolTaskAdd   = "fanin_task_add"
	ToolTaskList  = "fanin_task_list"
	ToolCancel    = "fanin_cancel"
	ToolSupersede = "fanin_supersede"
	ToolTaskEdit  = "fanin_task_edit"
	ToolWhy       = "fanin_why"
)

// ServerName is the implementation name the server announces.
const ServerName = "fanin-owner"

// ConfirmedTaskInput is the input of a destructive tool that acts on one task.
type ConfirmedTaskInput struct {
	Task    string `json:"task" jsonschema:"task id"`
	Confirm bool   `json:"confirm,omitempty" jsonschema:"must be true: pass it only after the owner agreed"`
}

// CancelInput is the input of fanin_cancel.
type CancelInput struct {
	Task        string `json:"task" jsonschema:"task id"`
	Replacement string `json:"replacement,omitempty" jsonschema:"id of the task that takes over; empty for none"`
	Reason      string `json:"reason,omitempty" jsonschema:"why, for the log"`
	Cascade     bool   `json:"cascade,omitempty" jsonschema:"also cancel the tasks that wait on it, recursively; not with a replacement"`
	Confirm     bool   `json:"confirm,omitempty" jsonschema:"must be true: pass it only after the owner agreed"`
}

// SupersedeInput is the input of fanin_supersede.
type SupersedeInput struct {
	Task   string `json:"task" jsonschema:"id of the failed or canceled task"`
	By     string `json:"by" jsonschema:"id of the task that replaces it"`
	Reason string `json:"reason,omitempty" jsonschema:"why, for the log"`
}

// TaskAddInput is the input of fanin_task_add; it mirrors the body of POST /api/v1/tasks.
type TaskAddInput struct {
	ID           string   `json:"id,omitempty" jsonschema:"task id; empty lets the daemon pick one"`
	Project      string   `json:"project" jsonschema:"project name from the config"`
	Task         string   `json:"task,omitempty" jsonschema:"the task text; one of task, analyze or plan is required"`
	Analyze      string   `json:"analyze,omitempty" jsonschema:"a question to analyze instead of a change"`
	Plan         string   `json:"plan,omitempty" jsonschema:"a goal to split into tasks instead of a change"`
	Model        string   `json:"model,omitempty" jsonschema:"model override"`
	Worker       string   `json:"worker,omitempty" jsonschema:"worker kind override"`
	After        []string `json:"after,omitempty" jsonschema:"ids of tasks that must finish first"`
	AllowedPaths []string `json:"allowed_paths,omitempty" jsonschema:"file scope of the task"`
	Branch       string   `json:"branch,omitempty" jsonschema:"a pushed branch to continue; needs pr"`
	PR           int      `json:"pr,omitempty" jsonschema:"the open PR of that branch"`
	Priority     string   `json:"priority,omitempty" jsonschema:"high or normal; default normal"`
	Labels       []string `json:"labels,omitempty" jsonschema:"labels for the project's model rules"`
	Upgrade      bool     `json:"upgrade,omitempty" jsonschema:"ask for the next stronger model"`
	FixFor       string   `json:"fix_for,omitempty" jsonschema:"task, PR or hold this task fixes; joins the fix lane"`
	Replaces     string   `json:"replaces,omitempty" jsonschema:"failed or canceled task the new task supersedes"`
}

// TaskListInput is the input of fanin_task_list.
type TaskListInput struct {
	Project string `json:"project,omitempty" jsonschema:"limit the answer to one project; default all projects"`
}

// ReasonInput is the input of the tools that act on one task with the owner's reason.
type ReasonInput struct {
	Task   string `json:"task" jsonschema:"task id"`
	Reason string `json:"reason,omitempty" jsonschema:"why, for the log"`
}

// PriorityInput is the input of fanin_priority.
type PriorityInput struct {
	Task     string `json:"task" jsonschema:"task id of a queued task"`
	Priority string `json:"priority" jsonschema:"high or normal"`
}

// ReleaseInput is the input of fanin_release.
type ReleaseInput struct {
	Task      string `json:"task" jsonschema:"task id"`
	DropAfter string `json:"drop_after,omitempty" jsonschema:"the one failed or canceled after-task to drop; empty drops all"`
	Reason    string `json:"reason,omitempty" jsonschema:"why, for the log"`
}

// AnswerInput is the input of fanin_answer.
type AnswerInput struct {
	Task   string `json:"task" jsonschema:"task id of the open question"`
	Answer string `json:"answer,omitempty" jsonschema:"option number 1-9, or free text when the question allows text"`
	Text   string `json:"text,omitempty" jsonschema:"text to type into a dialog's free-text option (Type something.); answer may name that option or stay empty"`
	// QuestionID and Revision come from fanin_questions; a question answered or replaced since is refused.
	QuestionID string `json:"question_id,omitempty" jsonschema:"id of the question you answer, from fanin_questions"`
	Revision   int64  `json:"revision,omitempty" jsonschema:"task_revision of that question, from fanin_questions"`
}

// StatusInput is the input of fanin_status.
type StatusInput struct {
	Project string `json:"project,omitempty" jsonschema:"limit the answer to one project; default all projects"`
}

// QuestionsInput is the input of fanin_questions; it takes no arguments.
type QuestionsInput struct{}

type server struct {
	c       *client.Client
	baseURL string
}

// New returns the owner MCP server. Every tool calls the daemon at baseURL through c; a failed call is a tool
// error, never a success message.
func New(c *client.Client, baseURL, version string) *mcp.Server {
	s := &server{c: c, baseURL: baseURL}
	srv := mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: version}, nil)
	faninmcp.RejectUnknownArguments(srv)
	mcp.AddTool(srv, faninmcp.ReadOnlyTool(&mcp.Tool{
		Name:        ToolQuestions,
		Description: "List the open owner questions, oldest first, with their options and the recommended one.",
	}, "Open questions"), s.questions)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolAnswer,
		Description: "Answer the open question of a task. An option number must name one of the question's options; text is typed into a dialog's free-text option (Type something.); an invalid answer is refused with the options and nothing is sent. Pass question_id and revision (task_revision) from fanin_questions: an answer to a question that was answered in the pane, replaced or left behind by the task is refused as stale.",
	}, "Answer a question", false, false), s.answer)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolGo,
		Description: "Ask to release a ready task (state gating) for merge. Ask the owner, then pass confirm=true. It changes nothing: it answers a pending confirmation (id and expiry) that only the owner approves, with fanin confirm <id> or Approve in the web UI; no tool approves it.",
	}, "Release a task for merge", true, false), s.goTask)
	mcp.AddTool(srv, faninmcp.ReadOnlyTool(&mcp.Tool{
		Name:        ToolStatus,
		Description: "Read what is open: tasks, runs, questions, holds, project locks and the newest event per project.",
	}, "Status"), s.status)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolResume,
		Description: "Queue a paused, needs_owner or failed task for a fresh run; its open run ends and its questions close.",
	}, "Resume a task", false, false), s.withReason(ToolResume, (*client.Client).ResumeTask))
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolRelease,
		Description: "Drop the waits of a queued task on failed or canceled tasks, so it can start.",
	}, "Release a task's waits", false, true), s.release)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolPriority,
		Description: "Set the priority of a queued task to high or normal; a high task starts before normal ones.",
	}, "Set a task's priority", false, true), s.priority)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolTaskAdd,
		Description: "Queue a new task in a project: project plus one of task, analyze or plan. Answers with the queued task.",
	}, "Queue a task", false, false), s.taskAdd)
	mcp.AddTool(srv, faninmcp.ReadOnlyTool(&mcp.Tool{
		Name:        ToolTaskList,
		Description: "List the open tasks, of one project or of all, as JSON.",
	}, "Open tasks"), s.taskList)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolCancel,
		Description: "Ask to cancel a task and end its run, optionally naming the task that takes over. Ask the owner, then pass confirm=true. It changes nothing: it answers a pending confirmation (id and expiry) that only the owner approves, with fanin confirm <id> or Approve in the web UI; no tool approves it.",
	}, "Cancel a task", true, false), s.cancel)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolSupersede,
		Description: "Point a failed or canceled task at the task that replaces it; every wait on the old task follows the new one.",
	}, "Supersede a task", false, true), s.supersede)
	mcp.AddTool(srv, faninmcp.WriteTool(&mcp.Tool{
		Name:        ToolTaskEdit,
		Description: "Edit the text, title, model, priority or waits of a queued task that never started; the id and queue place stay. A started task is refused: queue a replacement instead. Answers with the task, the changed fields and the intake warnings.",
	}, "Edit a queued task", false, true), s.taskEdit)
	mcp.AddTool(srv, faninmcp.ReadOnlyTool(&mcp.Tool{
		Name:        ToolWhy,
		Description: "Name in one sentence what holds a task: reason_code, sentence and since, as JSON.",
	}, "Why a task does not move"), s.why)
	return addQueueBatch(srv, s)
}

// pendingResult names the pending confirmation and says that only the owner approves it (SCENARIOS OA-78).
func pendingResult(c wire.Confirmation) *mcp.CallToolResult {
	return textResult(client.PendingLine(c) + "; tell the owner: only they approve it, with fanin confirm " + c.ID +
		" or Approve in the web UI; no MCP tool can approve it")
}

// confirmed refuses a destructive call the owner has not agreed to: the agent asks the owner, then passes
// confirm=true. It returns nil when confirmed, else the tool error to answer with; nothing is sent then.
func confirmed(tool, what string, confirm bool) *mcp.CallToolResult {
	if confirm {
		return nil
	}
	return failText("%s: %s is destructive; ask the owner, then call again with confirm=true; nothing was done", tool, what)
}

func (s *server) taskAdd(ctx context.Context, _ *mcp.CallToolRequest, in TaskAddInput) (*mcp.CallToolResult, any, error) {
	if in.Project == "" || (in.Task == "" && in.Analyze == "" && in.Plan == "") {
		return failText("%s needs project and one of task, analyze or plan; pass them", ToolTaskAdd), nil, nil
	}
	t, err := s.c.AddTask(ctx, wire.TaskRequest{ID: in.ID, Project: in.Project, Task: in.Task, Analyze: in.Analyze,
		Plan: in.Plan, Model: in.Model, Worker: in.Worker, After: in.After, AllowedPaths: in.AllowedPaths,
		Branch: in.Branch, PR: in.PR, Priority: in.Priority, Labels: in.Labels, Upgrade: in.Upgrade, FixFor: in.FixFor,
		Replaces: in.Replaces})
	if err != nil {
		return s.fail(ToolTaskAdd, err), nil, nil
	}
	return jsonResult(ToolTaskAdd, t)
}

func (s *server) taskList(ctx context.Context, _ *mcp.CallToolRequest, in TaskListInput) (*mcp.CallToolResult, any, error) {
	ts, err := s.c.Tasks(ctx, in.Project)
	if err != nil {
		return s.fail(ToolTaskList, err), nil, nil
	}
	return jsonResult(ToolTaskList, ts)
}

func (s *server) cancel(ctx context.Context, _ *mcp.CallToolRequest, in CancelInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolCancel), nil, nil
	}
	if res := confirmed(ToolCancel, "cancel task "+in.Task, in.Confirm); res != nil {
		return res, nil, nil
	}
	c, err := s.c.RequestCancel(ctx, in.Task, in.Replacement, in.Reason, in.Cascade)
	if err != nil {
		return s.fail(ToolCancel+" "+in.Task, err), nil, nil
	}
	return pendingResult(c), nil, nil
}

// supersede is the handler of fanin_supersede (SCENARIOS OA-48).
func (s *server) supersede(ctx context.Context, _ *mcp.CallToolRequest, in SupersedeInput) (*mcp.CallToolResult, any,
	error) {
	if in.Task == "" || in.By == "" {
		return failText("%s needs task and by; pass the old and the new task id", ToolSupersede), nil, nil
	}
	ack, err := s.c.Supersede(ctx, in.Task, in.By, in.Reason)
	if err != nil {
		return s.fail(ToolSupersede+" "+in.Task, err), nil, nil
	}
	return textResult(in.Task + ": " + ack.Detail), nil, nil
}

func (s *server) questions(ctx context.Context, _ *mcp.CallToolRequest, _ QuestionsInput) (*mcp.CallToolResult, any, error) {
	qs, err := s.c.Questions(ctx)
	if err != nil {
		return s.fail(ToolQuestions, err), nil, nil
	}
	return jsonResult(ToolQuestions, qs)
}

func (s *server) answer(ctx context.Context, _ *mcp.CallToolRequest, in AnswerInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" || (in.Answer == "" && in.Text == "") {
		return failText("%s needs task and answer or text; pass them", ToolAnswer), nil, nil
	}
	ack, err := s.c.Answer(ctx, in.Task, wire.AnswerRequest{Answer: in.Answer, Text: in.Text, QuestionID: in.QuestionID,
		Revision: in.Revision})
	if err != nil {
		return s.fail(ToolAnswer+" "+in.Task, err), nil, nil
	}
	return textResult(in.Task + ": " + ack.Detail), nil, nil
}

// withReason is the handler of a tool that calls an owner command on one task with a reason.
func (s *server) withReason(tool string, call func(*client.Client, context.Context, string, string) (wire.Ack,
	error)) mcp.ToolHandlerFor[ReasonInput, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in ReasonInput) (*mcp.CallToolResult, any, error) {
		if in.Task == "" {
			return failText("%s needs a task; pass its id", tool), nil, nil
		}
		ack, err := call(s.c, ctx, in.Task, in.Reason)
		if err != nil {
			return s.fail(tool+" "+in.Task, err), nil, nil
		}
		return textResult(in.Task + ": " + ack.Detail), nil, nil
	}
}

// release is the handler of fanin_release (SCENARIOS OA-12).
func (s *server) release(ctx context.Context, _ *mcp.CallToolRequest, in ReleaseInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolRelease), nil, nil
	}
	ack, err := s.c.ReleaseTask(ctx, in.Task, in.DropAfter, in.Reason)
	if err != nil {
		return s.fail(ToolRelease+" "+in.Task, err), nil, nil
	}
	return textResult(in.Task + ": " + ack.Detail), nil, nil
}

func (s *server) goTask(ctx context.Context, _ *mcp.CallToolRequest, in ConfirmedTaskInput) (*mcp.CallToolResult, any, error) {
	if in.Task == "" {
		return failText("%s needs a task; pass its id", ToolGo), nil, nil
	}
	if res := confirmed(ToolGo, "release task "+in.Task+" for merge", in.Confirm); res != nil {
		return res, nil, nil
	}
	c, err := s.c.RequestGo(ctx, in.Task)
	if err != nil {
		return s.fail(ToolGo+" "+in.Task, err), nil, nil
	}
	return pendingResult(c), nil, nil
}

func (s *server) status(ctx context.Context, _ *mcp.CallToolRequest, in StatusInput) (*mcp.CallToolResult, any, error) {
	snap, err := s.c.Snapshot(ctx)
	if err != nil {
		return s.fail(ToolStatus, err), nil, nil
	}
	if in.Project != "" {
		if !slices.Contains(snap.Projects, in.Project) {
			return failText("%s: project %q is not in the config or the store; known: %s",
				ToolStatus, in.Project, strings.Join(snap.Projects, ", ")), nil, nil
		}
		snap = forProject(snap, in.Project)
	}
	return jsonResult(ToolStatus, snap)
}

// forProject keeps only what belongs to project.
func forProject(snap wire.Snapshot, project string) wire.Snapshot {
	out := wire.Snapshot{Projects: []string{project}, LastSeq: snap.LastSeq}
	tasks := map[string]bool{}
	for _, t := range snap.Tasks {
		if t.Project == project {
			tasks[t.ID] = true
			out.Tasks = append(out.Tasks, t)
		}
	}
	for _, r := range snap.Runs {
		if tasks[r.TaskID] {
			out.Runs = append(out.Runs, r)
		}
	}
	for _, q := range snap.Questions {
		if q.Project == project {
			out.Questions = append(out.Questions, q)
		}
	}
	for _, h := range snap.Holds {
		if h.Project == project {
			out.Holds = append(out.Holds, h)
		}
	}
	for _, l := range snap.Locks {
		if l.Project == project {
			out.Locks = append(out.Locks, l)
		}
	}
	for _, ev := range snap.Latest {
		if ev.Project == project {
			out.Latest = append(out.Latest, ev)
		}
	}
	return out
}

// fail turns a failed daemon call into a tool error that names the call, the cause and, for a connection
// failure, the daemon URL.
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

func jsonResult(what string, v any) (*mcp.CallToolResult, any, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return failText("%s: encode the answer: %v", what, err), nil, nil
	}
	return textResult(string(b)), nil, nil
}

func (s *server) priority(ctx context.Context, _ *mcp.CallToolRequest, in PriorityInput) (*mcp.CallToolResult, any,
	error) {
	if in.Task == "" || in.Priority == "" {
		return failText("%s needs task and priority; pass both", ToolPriority), nil, nil
	}
	ack, err := s.c.SetPriority(ctx, in.Task, in.Priority)
	if err != nil {
		return s.fail(ToolPriority+" "+in.Task, err), nil, nil
	}
	return textResult(in.Task + ": " + ack.Detail), nil, nil
}
