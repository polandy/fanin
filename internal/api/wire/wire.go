// Package wire holds the JSON types of the fanin HTTP API; the server and the Go client share them.
package wire

import "time"

// Statuses: StatusOK is a healthy fanind, StatusDegraded one that runs but reports problems such as a database over its budget,
// StatusUnchanged the answer to a worker report identical to the run's last result (SCENARIOS WD-18).
const (
	StatusOK        = "ok"
	StatusDegraded  = "degraded"
	StatusUnchanged = "unchanged"
)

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
	// CodeDraining is a command that would start work while fanind drains for a restart (SCENARIOS RP-20).
	CodeDraining = "draining"
	// CodeDeliveryFailed is an answer that could not reach the worker; nothing was recorded.
	CodeDeliveryFailed = "delivery_failed"
	// CodeStale is an answer to a question or task revision that is no longer open; nothing was sent.
	CodeStale = "stale"
	// CodeProviderDown is an identity provider that could not be read; nobody signed in.
	CodeProviderDown = "provider_down"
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
	// Outcome is queued, duplicate, ignored, deploying or head_seen.
	Outcome string `json:"outcome"`
	// Task is the queued or already queued task.
	Task string `json:"task,omitempty"`
}

// IntakeWarning is one thin-task finding: a stable code and a message that names the fix (SCENARIOS IN-14).
type IntakeWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Task is one task of a project.
type Task struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Title   string `json:"title"`
	// Prompt is the task text; the snapshot leaves it empty, GET /api/v1/tasks/{id} carries it.
	Prompt    string `json:"prompt"`
	Shape     string `json:"shape"`
	State     string `json:"state"`
	OwnerTask bool   `json:"owner_task"`
	// Priority is high, normal or low (SCENARIOS CH-6, CH-42).
	Priority string `json:"priority"`
	// Rank orders the tasks of a project within a priority; lower starts first (SCENARIOS CH-42).
	Rank  int64    `json:"rank"`
	After []string `json:"after"`
	// AfterError marks After as the raw waits when their superseded_by chains did not resolve (SCENARIOS CH-17).
	AfterError string `json:"after_error,omitempty"`
	Model      string `json:"model"`
	// ModelRule is the rule that chose Model (owner, flag, label:x, path:glob, shape:x, project, picked, default);
	// empty before the first run (SCENARIOS MC-5).
	ModelRule string   `json:"model_rule,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Upgrade   bool     `json:"upgrade,omitempty"`
	// FixLane marks a task of the fix lane (SCENARIOS CH-8).
	FixLane bool `json:"fix_lane,omitempty"`
	// FixLaneSeq is the task's place in the fix lane's queue; 0 outside the lane (SCENARIOS CH-21).
	FixLaneSeq int64 `json:"fix_lane_seq,omitempty"`
	// DuplicateOf names the open lane task whose cause this queued task shares; it stays out of the lane (CH-39).
	DuplicateOf string `json:"duplicate_of,omitempty"`
	// Milestone is the milestone the task belongs to and Size its size class; empty when unset (SCENARIOS MS-4).
	Milestone string `json:"milestone,omitempty"`
	Size      string `json:"size,omitempty"`
	Worker    string `json:"worker,omitempty"`
	// AllowedPaths is the task's file scope; empty means none.
	AllowedPaths []string `json:"allowed_paths,omitempty"`
	// Warnings are the thin-task findings intake recorded for the task (SCENARIOS IN-14).
	Warnings []IntakeWarning `json:"warnings,omitempty"`
	// Branch and PR are the pushed branch and open PR the task continues; empty and 0 when it starts afresh.
	Branch string `json:"branch,omitempty"`
	PR     int    `json:"pr,omitempty"`
	// Revision counts the writes of the task.
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// StateSince is when the task entered its current state; a write that keeps the state leaves it (SCENARIOS OB-37).
	StateSince time.Time `json:"state_since"`
	// GateVerdict is the task's latest gate verdict; nil when the gate has not answered (SCENARIOS UI-11).
	GateVerdict *GateVerdict `json:"gate_verdict,omitempty"`
	// Triage is the class of the task's latest failure triage; empty before one (SCENARIOS TR-6).
	Triage string `json:"triage,omitempty"`
	// PRURL links the verdict's PR on its forge; empty when the forge has no base URL.
	PRURL string `json:"pr_url,omitempty"`
	// FixOrigin is set by the task read on a fix task of a red base branch (SCENARIOS UI-30).
	FixOrigin *FixOrigin `json:"fix_origin,omitempty"`
	// ForgeLinks and KnownSHAs are set by the task read only (SCENARIOS UI-29).
	ForgeLinks *ForgeLinks `json:"forge_links,omitempty"`
	KnownSHAs  []string    `json:"known_shas,omitempty"`
	// ResultURL is the route that serves the task's result file; empty when the task has none (SCENARIOS AF-1).
	ResultURL string `json:"result_url,omitempty"`
	// Attachments are the files a PR run reported, served read-only (SCENARIOS AF-5).
	Attachments []Attachment `json:"attachments,omitempty"`
	// Waiting is why a queued task does not start; nil when nothing holds it back (SCENARIOS UI-R15).
	Waiting *Waiting `json:"waiting,omitempty"`
	// Stage is the pipeline stage of the task (SCENARIOS UI-R13).
	Stage string `json:"stage"`
	// Attention says why the task needs the owner or is stuck; nil when it moves on its own (SCENARIOS UI-R13).
	Attention *Attention `json:"attention,omitempty"`
	// Editable marks a queued or backlog task without a run: PATCH /api/v1/tasks/{id} may change it (SCENARIOS IN-7).
	Editable bool `json:"editable,omitempty"`
}

// Budget is the usage of one run; Effort is empty before the raise step.
type Budget struct {
	FixRounds    int    `json:"fix_rounds"`
	ReviewNudges int    `json:"review_nudges"`
	Stalls       int    `json:"stalls"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	TotalTokens  int64  `json:"total_tokens"`
	Effort       string `json:"effort,omitempty"`
	OverBudget   string `json:"over_budget,omitempty"`
	TokenMedian  int64  `json:"token_median,omitempty"`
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
	// TailTruncated says the tail is only the newest part: the task read cut it, or the run ended and kept its last lines.
	TailTruncated bool `json:"tail_truncated,omitempty"`
}

// Option is one choice of an owner question.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	// FreeText marks a dialog option that takes text: answer it with Text.
	FreeText bool `json:"free_text,omitempty"`
}

// Question states.
const (
	// QuestionOpen is a question the owner has not answered.
	QuestionOpen = "open"
	// QuestionAnswered is a question that is closed, by an answer or by fanin.
	QuestionAnswered = "answered"
)

// Question is an owner question; it is open while AnsweredAt is zero.
type Question struct {
	ID string `json:"id"`
	// State is QuestionOpen or QuestionAnswered.
	State     string   `json:"state"`
	TaskID    string   `json:"task_id"`
	RunID     string   `json:"run_id"`
	Project   string   `json:"project"`
	Kind      string   `json:"kind"`
	AllowText bool     `json:"allow_text"`
	Question  string   `json:"question"`
	Options   []Option `json:"options"`
	// Recommended is the number of the recommended option, counted from 1 like an answer's option number.
	Recommended int `json:"recommended"`
	// WidenPaths are the globs a scope question's widen option adds to allowed_paths (SCENARIOS SC-3).
	WidenPaths []string `json:"widen_paths,omitempty"`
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
	ID      string `json:"id"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Reason  string `json:"reason"`
	FixTask string `json:"fix_task"`
	// PR is the release PR a release hold waits for; 0 for the other kinds (SCENARIOS MG-31).
	PR int `json:"pr,omitempty"`
	// Scope is what lifts a ci hold: base or branches; PRs are the PRs a branches hold covers (SCENARIOS FX-2).
	Scope     string    `json:"scope"`
	PRs       []int     `json:"prs,omitempty"`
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
	// WorkerDecisions are the routine decisions workers took, in any state, oldest first (SCENARIOS OA-42).
	WorkerDecisions []Decision `json:"worker_decisions"`
	// WorkerDecisionsTotal counts every recorded decision; WorkerDecisions lists the newest few and every open one.
	WorkerDecisionsTotal int `json:"worker_decisions_total"`
	// DoneOmitted counts the done tasks the snapshot left out: finished before done_since or beyond the cap.
	DoneOmitted int `json:"done_omitted"`
	// MergedToday are the tasks done on the clock's current day, newest first (SCENARIOS UI-R13).
	MergedToday []MergedTask `json:"merged_today"`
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
	// Leases are the daemon-owned activities in flight: reviews, gate reads, hooks, picker and plan runs (DP-6).
	Leases []Lease `json:"leases"`
	// Milestones are the planned and open milestones of every project with their progress (SCENARIOS MS-14).
	Milestones []Milestone `json:"milestones"`
	// Drain says whether fanind drains and which verify runs are in flight (SCENARIOS RP-20, DP-6).
	Drain Drain `json:"drain"`
	// ForgeLimits are the forge accounts that wait out a rate limit, by forge name (SCENARIOS GH-36).
	ForgeLimits []ForgeLimit `json:"forge_limits"`
	// ModelLimits are the model quotas that wait out a usage limit, by kind (SCENARIOS GH-69).
	ModelLimits []ModelLimit `json:"model_limits"`
	Stream      Stream       `json:"stream"`
	LastSeq     int64        `json:"last_seq"`
}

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
	// SlotsNote names why SlotsUsed is above MaxParallel; empty while it is not (SCENARIOS UI-R13).
	SlotsNote string `json:"slots_note,omitempty"`
	ActivePRs int    `json:"active_prs"`
	ParkedPRs int    `json:"parked_prs"`
	// Paused is true while a pause is requested or in force, until the project is resumed.
	Paused bool `json:"paused"`
	// PausedSince is when the pause was requested and ResumeAt when it ends by itself; both are absent while the
	// project is not paused, ResumeAt also for a pause without an end (SCENARIOS FP-16).
	PausedSince *time.Time `json:"paused_since,omitempty"`
	ResumeAt    *time.Time `json:"resume_at,omitempty"`
	// PauseSource is PauseSourceOwner or PauseSourceAuto (a breaker, hold or limit); absent while not paused.
	PauseSource string `json:"pause_source,omitempty"`
	// Color is the effective palette name; ColorSource says whether it is derived or an override.
	Color       string `json:"color"`
	ColorSource string `json:"color_source"`
	// StateBudgets maps a task state to the seconds the project allows it before the UI marks its age as over budget;
	// a state without an entry has no budget (SCENARIOS UI-R27).
	StateBudgets map[string]int64 `json:"state_budgets,omitempty"`
	// Error says why the project's config could not be read.
	Error string `json:"error,omitempty"`
	// WhyNothing is the one line why nothing starts: the project has ready tasks but no worker (SCENARIOS UI-R15).
	WhyNothing string `json:"why_nothing,omitempty"`
	// FixLane is the project's current fix lane task; absent while the lane is empty (SCENARIOS WD-27).
	FixLane *FixLane `json:"fix_lane,omitempty"`
}

// FixLane is the fix lane task of a project: the oldest open one.
type FixLane struct {
	Task string `json:"task"`
	// Target is the title of the task, which names what it fixes.
	Target string `json:"target"`
	// Since is when the task joined the lane.
	Since time.Time `json:"since"`
	// BlockedReason is stop_hold, no_slot or store_unreadable while the task is ready and cannot start; empty otherwise.
	BlockedReason string `json:"blocked_reason,omitempty"`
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

// The page size of the event stream's replay: the default, and the most a limit may ask for.
const (
	EventPageSize = 500
	EventPageMax  = 2000
)

// EventPageType is the SSE event type that ends a replay page; its id is the last event of the page.
const EventPageType = "page"

// EventPage is the data of the page event: Next is the cursor to resume from (after=Next).
type EventPage struct {
	Next int64 `json:"next"`
}

// Questions is the answer of GET /api/v1/questions: the open owner questions, oldest first.
type Questions struct {
	Questions []Question `json:"questions"`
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
	// Events are the newest DetailEvents events of the task, oldest first (AC-14).
	Events []Event `json:"events"`
	// EventsTruncated says older events were left out; GET /api/v1/tasks/{id}/events pages them.
	EventsTruncated bool `json:"events_truncated,omitempty"`
	// EventsNextCursor continues the event page after the newest event shown; empty when the task has none.
	EventsNextCursor string `json:"events_next_cursor,omitempty"`
	// Edits are the edits of the task before its first run, oldest first, each with the values it replaced (IN-7).
	Edits []TaskEdit `json:"edits"`
}
