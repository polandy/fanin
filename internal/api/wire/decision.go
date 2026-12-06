package wire

import "time"

// Decision is a routine question a worker decided itself; Chosen is the 1-based option it took and State is
// open, confirmed or overturned.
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
	DecidedBy  string    `json:"decided_by,omitempty"`
	State      string    `json:"state"`
	Text       string    `json:"text,omitempty"`
	FollowUp   string    `json:"follow_up,omitempty"`
	DecidedAt  time.Time `json:"decided_at"`
	ResolvedAt time.Time `json:"resolved_at,omitzero"`
}

// Decisions is the body of GET /api/v1/decisions: important ones first, each group oldest first.
type Decisions struct {
	Decisions []Decision `json:"decisions"`
}

// OverturnRequest is the body of POST /api/v1/decisions/{id}/overturn: the owner's correction.
type OverturnRequest struct {
	Text string `json:"text"`
}
