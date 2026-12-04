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

// WhoAmI is the answer of GET /api/v1/whoami: the user a trusted proxy vouches for on this request, empty when the
// request goes through no trusted proxy and commands need the owner token (SCENARIOS PA-5).
type WhoAmI struct {
	ProxyUser string `json:"proxy_user,omitempty"`
}

// Health is the answer of GET /api/v1/health.
type Health struct {
	Status string `json:"status"`
	// Version is the build version of the running fanind.
	Version string `json:"version"`
	// Commit is the commit fanind was built from.
	Commit string `json:"commit"`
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
	// ModelRule is the rule that chose Model (owner, flag, label:x, path:glob, shape:x, project, picked, default);
	// empty before the first run (SCENARIOS MC-5).
	ModelRule string   `json:"model_rule,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Upgrade   bool     `json:"upgrade,omitempty"`
	// FixLane marks a task of the fix lane (SCENARIOS CH-8).
	FixLane bool   `json:"fix_lane,omitempty"`
	Worker  string `json:"worker,omitempty"`
	// AllowedPaths is the task's file scope; empty means none.
	AllowedPaths []string `json:"allowed_paths,omitempty"`
	// Branch and PR are the pushed branch and open PR the task continues; empty and 0 when it starts afresh.
	Branch string `json:"branch,omitempty"`
	PR     int    `json:"pr,omitempty"`
	// Revision counts the writes of the task.
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// GateVerdict is the task's latest gate verdict; nil when the gate has not answered (SCENARIOS UI-11).
	GateVerdict *GateVerdict `json:"gate_verdict,omitempty"`
	// PRURL links the verdict's PR on its forge; empty when the forge has no base URL.
	PRURL string `json:"pr_url,omitempty"`
}

// VerdictUnparsed is the state of a gate verdict whose stored detail could not be read; its summary is the raw
// detail.
const VerdictUnparsed = "unparsed"

// GateVerdict is a gate's structured answer for one PR head (SCENARIOS UI-11).
type GateVerdict struct {
	// Gate is the forge kind that read the PR, "none" when no reader did; empty for an old verdict line.
	Gate string `json:"gate"`
	// State is green, pending, red or VerdictUnparsed.
	State string `json:"state"`
	// Ready is set when the PR waits for the owner's go.
	Ready   bool   `json:"ready"`
	PR      int    `json:"pr"`
	Head    string `json:"head,omitempty"`
	Summary string `json:"summary"`
	// Reviewer is the review context that passed, empty when the gate names none.
	Reviewer string    `json:"reviewer,omitempty"`
	At       time.Time `json:"at"`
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
	// Tail is the worker's pane tail at its latest stop; only a task read carries it, never the snapshot.
	Tail string `json:"tail,omitempty"`
	// TailTruncated says the task read kept only the newest part of the tail.
	TailTruncated bool `json:"tail_truncated,omitempty"`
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
	// Answer, AnsweredAt and AnsweredBy (owner, pane or fanin) are set on an answered question of a task read.
	Answer     string    `json:"answer,omitempty"`
	AnsweredAt time.Time `json:"answered_at,omitzero"`
	AnsweredBy string    `json:"answered_by,omitempty"`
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
	Version string `json:"version"`
	// Commit is the commit fanind was built from.
	Commit string `json:"commit"`
	// Deploy is the self-deploy record; absent when the daemon keeps none (SCENARIOS DP-2).
	Deploy    *Deploy    `json:"deploy,omitempty"`
	Projects  []string   `json:"projects"`
	Tasks     []Task     `json:"tasks"`
	Runs      []Run      `json:"runs"`
	Questions []Question `json:"questions"`
	Holds     []Hold     `json:"holds"`
	Locks     []Lock     `json:"locks"`
	Latest    []Event    `json:"latest"`
	// WorkerDecisions are the routine decisions workers took, open, confirmed and overturned, oldest first
	// (SCENARIOS OA-42).
	WorkerDecisions []Decision `json:"worker_decisions"`
	// Board is the owner board, one entry per project in Projects order.
	Board []BoardProject `json:"board"`
	// Hosts are the worker hosts with their agents; empty when the daemon has no fleet view.
	Hosts []Host `json:"hosts"`
	// Tokens are the token totals per project, task shape, model and phase (SCENARIOS OB-6).
	Tokens []TokenTotal `json:"tokens"`
	// TaskTokens are the newest tasks' tokens per model with their quality record (SCENARIOS OB-9, OB-10).
	TaskTokens []TaskTokens `json:"task_tokens"`
	// ProjectInfo is one entry per name in Projects, in that order (SCENARIOS UI-6).
	ProjectInfo []ProjectInfo `json:"project_info"`
	LastSeq     int64         `json:"last_seq"`
}

// The values of ProjectInfo.ColorSource.
const (
	ColorDerived  = "derived"
	ColorOverride = "override"
)

// ProjectInfo is what the config says about one project, with its pause flag and colour (SCENARIOS UI-6). When
// Error is set the config part is empty; Name, Paused and the derived colour are always there.
type ProjectInfo struct {
	Name        string `json:"name"`
	Host        string `json:"host,omitempty"`
	Forge       string `json:"forge,omitempty"`
	WorkerKind  string `json:"worker_kind,omitempty"`
	Runtime     string `json:"runtime,omitempty"`
	MaxParallel int    `json:"max_parallel"`
	// MaxActivePRs and MaxParkedPRs are the project's PR limits (SCENARIOS CH-8); 0 reads as the default.
	MaxActivePRs int `json:"max_active_prs,omitempty"`
	MaxParkedPRs int `json:"max_parked_prs,omitempty"`
	// SlotsUsed counts the runs that hold a slot of max_parallel; a gating task holds none (SCENARIOS CH-9).
	// ActivePRs and ParkedPRs count the open PRs by class, apart from the slots (SCENARIOS CH-12).
	SlotsUsed int `json:"slots_used"`
	ActivePRs int `json:"active_prs"`
	ParkedPRs int `json:"parked_prs"`
	// Paused is true while a pause is requested or in force, until the project is resumed.
	Paused bool `json:"paused"`
	// Color is the effective palette name; ColorSource says whether it is derived or an override.
	Color       string `json:"color"`
	ColorSource string `json:"color_source"`
	// Error says why the project's config could not be read.
	Error string `json:"error,omitempty"`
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

// Host is one machine, its agents and its load (SCENARIOS UI-9). A non-empty Warning means the host could not be
// read; Workers is then empty, the load stays and Reachable is false.
type Host struct {
	Name    string   `json:"name"`
	Warning string   `json:"warning,omitempty"`
	Workers []Worker `json:"workers"`
	// Capacity sums max_parallel of the projects on the host; Used counts the unfinished runs that live there.
	Capacity  int        `json:"capacity"`
	Used      int        `json:"used"`
	Projects  []string   `json:"projects"`
	Reachable bool       `json:"reachable"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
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
	// Actor is who the command behind the event acted for: owner or a proxy user; empty for fanin's own events.
	Actor string `json:"actor,omitempty"`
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

// CancelRequest is the optional body of POST /api/v1/tasks/{id}/cancel; an empty reason is the default one. A
// non-empty Replacement takes over the waits on the canceled task (SCENARIOS OA-22).
type CancelRequest struct {
	Reason      string `json:"reason,omitempty"`
	Replacement string `json:"replacement,omitempty"`
}

// ReasonRequest is the body of POST /api/v1/tasks/{id}/resume and /release, where it is optional, and of
// /expedite, where the reason is required (SCENARIOS OA-11, OA-12, OA-32).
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

// CIHoldRequest is the body of POST /api/v1/projects/{p}/holds/ci: the queued task that fixes a red base (SCENARIOS MG-8).
type CIHoldRequest struct {
	Fix    string `json:"fix"`
	Reason string `json:"reason,omitempty"`
}

// Ack is the answer of an owner command; Detail says what it did.
type Ack struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// TaskDetail is one task with its runs, questions, verdicts and events, oldest first (GET /api/v1/tasks/{id}).
type TaskDetail struct {
	Task      Task       `json:"task"`
	Runs      []Run      `json:"runs"`
	Questions []Question `json:"questions"`
	Verdicts  []Event    `json:"verdicts"`
	Events    []Event    `json:"events"`
}

// Tasks is the answer of GET /api/v1/tasks.
type Tasks struct {
	Tasks []Task `json:"tasks"`
}

// Decision is a routine question a worker decided itself; Chosen is the 1-based option it took and State is
// open, confirmed or overturned.
type Decision struct {
	ID         string    `json:"id"`
	TaskID     string    `json:"task_id"`
	RunID      string    `json:"run_id"`
	Project    string    `json:"project"`
	Question   string    `json:"question"`
	Options    []Option  `json:"options"`
	Chosen     int       `json:"chosen"`
	Why        string    `json:"why"`
	State      string    `json:"state"`
	Text       string    `json:"text,omitempty"`
	FollowUp   string    `json:"follow_up,omitempty"`
	DecidedAt  time.Time `json:"decided_at"`
	ResolvedAt time.Time `json:"resolved_at,omitzero"`
}

// Decisions is the body of GET /api/v1/decisions, oldest first.
type Decisions struct {
	Decisions []Decision `json:"decisions"`
}

// OverturnRequest is the body of POST /api/v1/decisions/{id}/overturn: the owner's correction.
type OverturnRequest struct {
	Text string `json:"text"`
}
