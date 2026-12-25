package wire

// AnswerRequest is the body of POST /api/v1/tasks/{id}/answer: an option number 1-9, or free text when the
// question allows it, or Text for a free-text dialog option. QuestionID and Revision bind it to the question the owner read; empty ones are not checked.
type AnswerRequest struct {
	Answer string `json:"answer,omitempty"`
	// Text is typed into a dialog's free-text option; Answer may name that option or stay empty.
	Text       string `json:"text,omitempty"`
	QuestionID string `json:"question_id,omitempty"`
	Revision   int64  `json:"revision,omitempty"`
	// Note, when set, goes into the prompt of the task's next run once; it must not be blank (SCENARIOS OA-101).
	Note *string `json:"note,omitempty"`
}

// CancelRequest is the optional body of POST /api/v1/tasks/{id}/cancel; an empty reason is the default one. A
// non-empty Replacement takes over the waits on the canceled task; Cascade cancels the tasks that wait on it too
// and excludes a replacement (SCENARIOS OA-22).
type CancelRequest struct {
	Reason      string `json:"reason,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Cascade     bool   `json:"cascade,omitempty"`
	// Origin and ApprovesNow are as in GoRequest.
	Origin      string `json:"origin,omitempty"`
	ApprovesNow bool   `json:"approves_now,omitempty"`
}

// GoRequest is the optional body of POST /api/v1/tasks/{id}/go. Origin is web, cli, mcp or api (empty means api);
// ApprovesNow says the asker approves in the same step. Both are information only (SCENARIOS UT-3).
type GoRequest struct {
	Origin      string `json:"origin,omitempty"`
	ApprovesNow bool   `json:"approves_now,omitempty"`
}

// SupersedeRequest is the body of POST /api/v1/tasks/{id}/supersede: By takes over every wait on the failed or
// canceled task (SCENARIOS OA-48).
type SupersedeRequest struct {
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
}

// ReasonRequest is the body of POST /api/v1/tasks/{id}/resume and /release, where it is optional, and of
// /expedite, where the reason is required (SCENARIOS OA-11, OA-12, OA-32).
type ReasonRequest struct {
	Reason string `json:"reason,omitempty"`
	// Force makes /expedite enter the fix lane although an open lane task fixes the same cause (SCENARIOS CH-39).
	Force bool `json:"force,omitempty"`
	// Now makes /expedite start the task at the next dispatch pass, ahead of every queued task (SCENARIOS OA-95).
	Now bool `json:"now,omitempty"`
	// Note, when set, goes into the prompt of the resumed task's next run once; it must not be blank (SCENARIOS OA-100).
	Note *string `json:"note,omitempty"`
}

// ReleaseRequest is the optional body of POST /api/v1/tasks/{id}/release; DropAfter names the one dead wait to
// drop, empty drops them all (SCENARIOS OA-12).
type ReleaseRequest struct {
	Reason    string `json:"reason,omitempty"`
	DropAfter string `json:"drop_after,omitempty"`
}

// PriorityRequest is the body of POST /api/v1/tasks/{id}/priority: high, normal or low (SCENARIOS OA-20, CH-42).
type PriorityRequest struct {
	Priority string `json:"priority"`
}

// LaneRequest is the body of POST /api/v1/tasks/{id}/lane: a lane of the task's project (SCENARIOS CH-66).
type LaneRequest struct {
	Lane string `json:"lane"`
}

// EditTaskRequest is the body of PATCH /api/v1/tasks/{id}: the fields to change; an absent one keeps its value
// (SCENARIOS IN-7).
type EditTaskRequest struct {
	Task     *string   `json:"task,omitempty"`
	Title    *string   `json:"title,omitempty"`
	Model    *string   `json:"model,omitempty"`
	Priority *string   `json:"priority,omitempty"`
	After    *[]string `json:"after,omitempty"`
}

// MoveRequest is the body of POST /api/v1/tasks/{id}/move: where the task goes in its project's queue; Ref names the
// other task of a before or after move (SCENARIOS OA-55).
type MoveRequest struct {
	// Place is before, after, top or bottom.
	Place string `json:"place"`
	Ref   string `json:"ref,omitempty"`
}

// ScopeRequest is the body of POST /api/v1/tasks/{id}/scope: the globs to add to the task's allowed_paths (SCENARIOS
// SC-3).
type ScopeRequest struct {
	Add    []string `json:"add"`
	Reason string   `json:"reason,omitempty"`
}

// PauseRequest is the optional body of POST /api/v1/projects/{p}/pause: For is a Go duration after which the
// project resumes by itself (SCENARIOS FP-13); no body or an empty For pauses with no end.
type PauseRequest struct {
	For string `json:"for,omitempty"`
}

// DeployDrainRequest is the body of POST /api/v1/deploy/drain: For is the Go duration the drain lasts (SCENARIOS DP-19).
type DeployDrainRequest struct {
	For string `json:"for"`
}

// ReleaseHoldRequest is the body of POST /api/v1/projects/{p}/holds/release: the release PR every other merge of
// the project waits for (SCENARIOS MG-31).
type ReleaseHoldRequest struct {
	PR     int    `json:"pr"`
	Reason string `json:"reason,omitempty"`
}

// CIHoldRequest is the body of POST /api/v1/projects/{p}/holds/ci: the queued task that fixes a red base (SCENARIOS MG-8).
type CIHoldRequest struct {
	Fix    string `json:"fix"`
	Reason string `json:"reason,omitempty"`
	// Scope is base (default) or branches; PRs are the open PRs a branches hold covers (SCENARIOS FX-2).
	Scope string `json:"scope,omitempty"`
	PRs   []int  `json:"prs,omitempty"`
}

// QueueOp is one op of a queue batch: a priority change of Task, a move (Place before, after, top or bottom; Ref
// names the other task of before and after), or both, priority first (SCENARIOS OA-61).
type QueueOp struct {
	Task     string `json:"task"`
	Priority string `json:"priority,omitempty"`
	Place    string `json:"place,omitempty"`
	Ref      string `json:"ref,omitempty"`
}

// QueueBatchRequest is the body of POST /api/v1/projects/{p}/queue/batch: ops applied in one transaction, all or
// none. A Revision above 0 must still be the project's queue revision, else 409 stale (SCENARIOS OA-61).
type QueueBatchRequest struct {
	Revision int64     `json:"revision,omitempty"`
	Ops      []QueueOp `json:"ops"`
}

// QueueBatchResult answers a queue batch: the queue revision it left and the batch that undoes it, guarded by that
// revision (SCENARIOS OA-61).
type QueueBatchResult struct {
	Status   string            `json:"status"`
	Revision int64             `json:"revision"`
	Undo     QueueBatchRequest `json:"undo"`
}
