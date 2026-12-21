package wire

import "time"

// Decision is a routine question a worker decided itself; Chosen is the 1-based option it took and State is
// pending, confirmed, overturned, void or (legacy) open.
type Decision struct {
	ID        string   `json:"id"`
	TaskID    string   `json:"task_id"`
	RunID     string   `json:"run_id"`
	Project   string   `json:"project"`
	Question  string   `json:"question"`
	Options   []Option `json:"options"`
	Chosen    int      `json:"chosen"`
	Why       string   `json:"why"`
	Important bool     `json:"important,omitempty"`
	// DecidedBy is "fanind" for a decision fanind took on its own; empty for the worker's.
	DecidedBy string `json:"decided_by,omitempty"`
	State     string `json:"state"`
	Text      string `json:"text,omitempty"`
	FollowUp  string `json:"follow_up,omitempty"`
	// ResolvedBy is merge, task_end or migration; empty while pending or for the owner. The UI words it merge or owner.
	ResolvedBy string `json:"resolved_by,omitempty"`
	// PR is the merged PR that confirmed the decision, or the open PR a pending decision goes in with; 0 for none.
	PR int `json:"pr,omitempty"`
	// SpecPath and SpecAnchor name the spec file and section that state the decision; empty when not recorded.
	SpecPath   string `json:"spec_path,omitempty"`
	SpecAnchor string `json:"spec_anchor,omitempty"`
	// SpecMissing is set on a task read while the review blocks the PR for a decision the spec lacks.
	SpecMissing bool      `json:"spec_missing,omitempty"`
	DecidedAt   time.Time `json:"decided_at"`
	ResolvedAt  time.Time `json:"resolved_at,omitzero"`
}

// Decisions is the body of GET /api/v1/decisions: one page of the log, newest first.
type Decisions struct {
	Decisions []Decision `json:"decisions"`
	// Total counts the decisions that match the filters, over every page.
	Total int `json:"total"`
	// NextBefore is the before value of the next page; empty on the last one.
	NextBefore string `json:"next_before,omitempty"`
}

// OverturnRequest is the body of POST /api/v1/decisions/{id}/overturn: the owner's correction.
type OverturnRequest struct {
	Text string `json:"text"`
}

// The status of one decision in a ConfirmDecisionsResult.
const (
	DecisionConfirmed = "confirmed"
	DecisionResolved  = "resolved"
	DecisionNotFound  = "not_found"
	DecisionFailed    = "error"
)

// ConfirmDecisionsRequest is the body of POST /api/v1/decisions/confirm: the ids of the decisions the owner saw.
type ConfirmDecisionsRequest struct {
	IDs []string `json:"ids"`
}

// DecisionResult is what the batch confirm did with one id; Detail says why unless it was confirmed.
type DecisionResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// ConfirmDecisionsResult is the answer to a batch confirm: one result per requested id in request order, and the
// count of each status. A resolved, unknown or failed decision does not fail the request.
type ConfirmDecisionsResult struct {
	Results   []DecisionResult `json:"results"`
	Confirmed int              `json:"confirmed"`
	Resolved  int              `json:"resolved"`
	NotFound  int              `json:"not_found"`
	Failed    int              `json:"failed"`
}
