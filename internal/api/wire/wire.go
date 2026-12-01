// Package wire holds the JSON types of the fanin HTTP API; the server and the Go client share them.
package wire

import "time"

// StatusOK is the status of a healthy fanind.
const StatusOK = "ok"

// Error codes of the JSON error format.
const (
	CodeNotFound     = "not_found"
	CodeUnauthorized = "unauthorized"
	CodeForbidden    = "forbidden"
	CodeBadRequest   = "bad_request"
	CodeTooLarge     = "too_large"
	CodeInternal     = "internal"
	CodeConflict     = "conflict"
	// CodeBusy is a queue that is full; the caller retries later.
	CodeBusy = "busy"
	// CodeDeliveryFailed is an answer that could not reach the worker; nothing was recorded.
	CodeDeliveryFailed = "delivery_failed"
	// CodeStale is an answer to a question or task revision that is no longer open; nothing was sent.
	CodeStale = "stale"
)

// Error is the body of every non-2xx answer, wrapped as {"error": {...}}.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorBody is the JSON document of a failed call.
type ErrorBody struct {
	Error Error `json:"error"`
}

// WebhookResult is the answer of POST /api/v1/webhooks/{name}.
type WebhookResult struct {
	// Outcome is queued, duplicate, ignored or deploying.
	Outcome string `json:"outcome"`
	// Task is the queued or already queued task.
	Task string `json:"task,omitempty"`
}

// Health is the answer of GET /api/v1/health.
type Health struct {
	Status string `json:"status"`
	// Version is the build version of the running fanind.
	Version string `json:"version"`
	// ForgeTokens says per forge, by name, whether its token_env is set; the value never leaves the daemon.
	ForgeTokens []ForgeToken `json:"forge_tokens,omitempty"`
}

// ForgeToken is whether the daemon holds the token of one forge.
type ForgeToken struct {
	Forge string `json:"forge"`
	// Env is the variable token_env names.
	Env string `json:"env"`
	// Set is true when that variable is non-empty in the daemon's environment.
	Set bool `json:"set"`
}

// Task is one task of a project.
type Task struct {
	ID        string `json:"id"`
	Project   string `json:"project"`
	Title     string `json:"title"`
	Prompt    string `json:"prompt"`
	Shape     string `json:"shape"`
	State     string `json:"state"`
	OwnerTask bool   `json:"owner_task"`
	// Priority is high or normal (SCENARIOS CH-6).
	Priority string   `json:"priority"`
	After    []string `json:"after"`
	Model    string   `json:"model"`
	Worker   string   `json:"worker,omitempty"`
	// AllowedPaths is the task's file scope; empty means none.
	AllowedPaths []string `json:"allowed_paths,omitempty"`
	// Branch and PR are the pushed branch and open PR the task continues; empty and 0 when it starts afresh.
	Branch string `json:"branch,omitempty"`
	PR     int    `json:"pr,omitempty"`
	// Revision counts the writes of the task.
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Budget is the usage of one run.
type Budget struct {
	FixRounds    int   `json:"fix_rounds"`
	ReviewNudges int   `json:"review_nudges"`
	Stalls       int   `json:"stalls"`
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

// Result is the last report of a run.
type Result struct {
	Kind     string `json:"kind"`
	PR       int    `json:"pr,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Issue    int    `json:"issue,omitempty"`
	IssueURL string `json:"issue_url,omitempty"`
	Text     string `json:"text,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Test     string `json:"test,omitempty"`
}

// Run is one worker session; its report token is never part of the API.
type Run struct {
	ID     string `json:"id"`
	TaskID string `json:"task_id"`
	Number int    `json:"number"`
	Slot   int    `json:"slot"`
	Branch string `json:"branch"`
	State  string `json:"state"`
	Budget Budget `json:"budget"`
	// Nudges counts the run's nudges by template name, such as nudge-fix; nil when there are none.
	Nudges map[string]int `json:"nudges,omitempty"`
	// ContextPct is the share of the worker's context window in use, 0 to 100.
	ContextPct int `json:"context_pct"`
	// Host, Agent, Kind, Runtime and Model say where and how the run lives; each is empty when unknown.
	Host      string    `json:"host,omitempty"`
	Agent     string    `json:"agent,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	Runtime   string    `json:"runtime,omitempty"`
	Model     string    `json:"model,omitempty"`
	Result    *Result   `json:"result,omitempty"`
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitzero"`
}

// Option is one choice of an owner question.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	// FreeText marks a dialog option that takes text: answer it with Text.
	FreeText bool `json:"free_text,omitempty"`
}

// Question is an owner question; it is open while AnsweredAt is zero.
type Question struct {
	ID          string   `json:"id"`
	TaskID      string   `json:"task_id"`
	RunID       string   `json:"run_id"`
	Project     string   `json:"project"`
	Kind        string   `json:"kind"`
	AllowText   bool     `json:"allow_text"`
	Question    string   `json:"question"`
	Options     []Option `json:"options"`
	Recommended int      `json:"recommended"`
	// TaskRevision is the task's revision when the question was asked; an answer names it.
	TaskRevision int64     `json:"task_revision"`
	AskedAt      time.Time `json:"asked_at"`
}

// Hold is an active project hold.
type Hold struct {
	ID        string    `json:"id"`
	Project   string    `json:"project"`
	Kind      string    `json:"kind"`
	Reason    string    `json:"reason"`
	FixTask   string    `json:"fix_task"`
	CreatedAt time.Time `json:"created_at"`
}

// Lock is a project lock. It is stale when its lease ran out or its holder is no open task or live run.
type Lock struct {
	Project    string    `json:"project"`
	Holder     string    `json:"holder"`
	AcquiredAt time.Time `json:"acquired_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Stale      bool      `json:"stale"`
}

// Snapshot is the answer of GET /api/v1/snapshot: everything open right now. Projects lists the configured
// projects in config order, then any other project the store names, sorted. Latest holds the newest event of
// each project. LastSeq is the newest event the snapshot already reflects; open the event stream with
// after=LastSeq to see only later changes.
type Snapshot struct {
	// Version is the build version of the running fanind.
	Version   string     `json:"version"`
	Projects  []string   `json:"projects"`
	Tasks     []Task     `json:"tasks"`
	Runs      []Run      `json:"runs"`
	Questions []Question `json:"questions"`
	Holds     []Hold     `json:"holds"`
	Locks     []Lock     `json:"locks"`
	Latest    []Event    `json:"latest"`
	// Board is the owner board, one entry per project in Projects order.
	Board []BoardProject `json:"board"`
	// Hosts are the worker hosts with their agents; empty when the daemon has no fleet view.
	Hosts []Host `json:"hosts"`
	// Tokens are the token totals per project, task shape, model and phase (SCENARIOS OB-6).
	Tokens  []TokenTotal `json:"tokens"`
	LastSeq int64        `json:"last_seq"`
}

// TokenTotal is the tokens of one project, task shape, model and phase. Billable weights cache creation 1.25, cache
// read 0.1 and output 5 against uncached input; Missing counts usage readings that never came, not zero tokens.
type TokenTotal struct {
	Project       string `json:"project"`
	Shape         string `json:"shape"`
	Model         string `json:"model"`
	Phase         string `json:"phase"`
	Calls         int    `json:"calls"`
	Missing       int    `json:"missing"`
	Input         int64  `json:"input"`
	CacheCreation int64  `json:"cache_creation"`
	CacheRead     int64  `json:"cache_read"`
	Output        int64  `json:"output"`
	Billable      int64  `json:"billable"`
}

// BoardTask is a task as the board lists it.
type BoardTask struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Shape     string    `json:"shape"`
	UpdatedAt time.Time `json:"updated_at"`
	// Blocked is set on a queued task with a dependency that is still open.
	Blocked bool `json:"blocked,omitempty"`
	// QuestionID names the open owner question of a task that waits for the owner.
	QuestionID string `json:"question_id,omitempty"`
	// Reason says why a waiting task without a question stopped: its last state detail or its dead wait.
	Reason string `json:"reason,omitempty"`
	// Priority is set on a high task only (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
}

// BoardDone is the Erledigt section: the tasks done in the project's current batch.
type BoardDone struct {
	Count  int         `json:"count"`
	Newest []BoardTask `json:"newest"`
}

// BoardReady is a PR that passed the gate and waits for the owner's go.
type BoardReady struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	PR    int    `json:"pr"`
	// Verdict is the gate's verdict line, such as "GREEN fix it; changes code".
	Verdict   string    `json:"verdict"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BoardProject is the board of one project (SCENARIOS ST-2).
type BoardProject struct {
	Project string `json:"project"`
	// Done counts the tasks done since the oldest task that is still open was created, and lists the newest few.
	Done BoardDone `json:"done"`
	// Next are the queued tasks that have not started.
	Next []BoardTask `json:"next"`
	// Waiting are the tasks that wait on the owner: needs_owner or paused.
	Waiting []BoardTask `json:"waiting"`
	// Ready are the gating tasks whose latest gate verdict says the PR is ready for the owner's go.
	Ready []BoardReady `json:"ready"`
	// Holds are the project's active CI and merge holds; each can be lifted.
	Holds []Hold `json:"holds"`
	// Decisions are the open decision-shaped tasks that are not already in Waiting.
	Decisions []BoardTask `json:"decisions"`
	// Running are the running tasks that are not decisions, each with its latest run (SCENARIOS UI-7).
	Running []BoardRun `json:"running"`
	// Gating are the gating and post_merge tasks with their PR and gate stage; Ready is a subset (SCENARIOS UI-7).
	Gating []BoardGate `json:"gating"`
	// Failed counts the failed tasks and lists the newest few with their reason (SCENARIOS UI-8).
	Failed BoardFailed `json:"failed"`
}

// BoardRun is a running task with its latest run; the run fields are empty while no run exists.
type BoardRun struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Shape     string    `json:"shape"`
	UpdatedAt time.Time `json:"updated_at"`
	// Priority is set on a high task only (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
	// PR is the PR the task continues; 0 when it has none.
	PR        int       `json:"pr,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Slot      int       `json:"slot,omitempty"`
	Host      string    `json:"host,omitempty"`
	StartedAt time.Time `json:"started_at,omitzero"`
}

// The gate stages of a BoardGate.
const (
	// GateStageChecking is a gate without a verdict, or one that neither waits on the go nor merges.
	GateStageChecking = "checking"
	// GateStageReady is a PR whose latest verdict waits on the owner's go.
	GateStageReady = "ready"
	// GateStageMerging is a PR that merges: a green verdict, an owner go after the verdict, or post_merge.
	GateStageMerging = "merging"
)

// BoardGate is a gating or post_merge task with its PR and gate stage.
type BoardGate struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	State     string    `json:"state"`
	Shape     string    `json:"shape"`
	UpdatedAt time.Time `json:"updated_at"`
	// Priority is set on a high task only (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
	// PR is from the latest verdict, else the task, else the latest run's result; 0 when none names one.
	PR    int    `json:"pr,omitempty"`
	Stage string `json:"stage"`
	// Verdict is the latest gate_verdict detail; empty before the first.
	Verdict string `json:"verdict,omitempty"`
}

// BoardFailed is the failed list: every failed task of the project counted, the newest few listed.
type BoardFailed struct {
	Count  int         `json:"count"`
	Newest []BoardTask `json:"newest"`
}

// Worker is one agent on a host. Kind is "managed" for a fanin worker and "owner" for an owner session.
type Worker struct {
	Agent   string `json:"agent"`
	Project string `json:"project"`
	Session string `json:"session"`
	Status  string `json:"status"`
	Kind    string `json:"kind"`
	TaskID  string `json:"task_id,omitempty"`
	// WaitingOwner is set while the agent waits on the owner.
	WaitingOwner bool `json:"waiting_owner"`
}

// The worker kinds.
const (
	WorkerManaged = "managed"
	WorkerOwner   = "owner"
)

// Host is one machine and its agents. A non-empty Warning means the host could not be read; Workers is then empty.
type Host struct {
	Name    string   `json:"name"`
	Warning string   `json:"warning,omitempty"`
	Workers []Worker `json:"workers"`
}

// Event is one entry of the event log, the data of a server-sent event.
type Event struct {
	Seq     int64     `json:"seq"`
	Type    string    `json:"type"`
	Project string    `json:"project"`
	TaskID  string    `json:"task_id"`
	RunID   string    `json:"run_id"`
	At      time.Time `json:"at"`
	Detail  string    `json:"detail"`
}

// Questions is the answer of GET /api/v1/questions: the open owner questions, oldest first.
type Questions struct {
	Questions []Question `json:"questions"`
}

// AnswerRequest is the body of POST /api/v1/tasks/{id}/answer: an option number 1-9, or free text when the
// question allows it, or Text for a free-text dialog option. QuestionID and Revision bind it to the question the owner read; empty ones are not checked.
type AnswerRequest struct {
	Answer string `json:"answer,omitempty"`
	// Text is typed into a dialog's free-text option; Answer may name that option or stay empty.
	Text       string `json:"text,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	Revision   int64  `json:"revision,omitempty"`
}

// CancelRequest is the optional body of POST /api/v1/tasks/{id}/cancel; an empty reason is the default one.
type CancelRequest struct {
	Reason string `json:"reason,omitempty"`
}

// ReasonRequest is the optional body of POST /api/v1/tasks/{id}/resume and /release (SCENARIOS OA-11, OA-12).
type ReasonRequest struct {
	Reason string `json:"reason,omitempty"`
}

// ReleaseRequest is the optional body of POST /api/v1/tasks/{id}/release; DropAfter names the one dead wait to
// drop, empty drops them all (SCENARIOS OA-12).
type ReleaseRequest struct {
	Reason    string `json:"reason,omitempty"`
	DropAfter string `json:"drop_after,omitempty"`
}

// PriorityRequest is the body of POST /api/v1/tasks/{id}/priority: high or normal (SCENARIOS OA-20).
type PriorityRequest struct {
	Priority string `json:"priority"`
}

// Ack is the answer of an owner command; Detail says what it did.
type Ack struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// TaskRequest is the body of POST /api/v1/tasks: an owner task, an owner question or a goal to plan.
type TaskRequest struct {
	ID      string   `json:"id,omitempty"`
	Project string   `json:"project"`
	Task    string   `json:"task,omitempty"`
	Analyze string   `json:"analyze,omitempty"`
	Plan    string   `json:"plan,omitempty"`
	Model   string   `json:"model,omitempty"`
	Worker  string   `json:"worker,omitempty"`
	After   []string `json:"after,omitempty"`
	// AllowedPaths is the task's file scope for the fanin/scope status (SCENARIOS SC-1).
	AllowedPaths []string `json:"allowed_paths,omitempty"`
	// Branch and PR name a pushed branch and its open PR to continue (SCENARIOS SP-17).
	Branch string `json:"branch,omitempty"`
	PR     int    `json:"pr,omitempty"`
	// Priority is high or normal; empty means normal (SCENARIOS CH-6).
	Priority string `json:"priority,omitempty"`
}

// Tasks is the answer of GET /api/v1/tasks.
type Tasks struct {
	Tasks []Task `json:"tasks"`
}
