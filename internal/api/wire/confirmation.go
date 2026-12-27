package wire

import "time"

// Confirmation is a go or cancel that waits for the confirm token's approval (SCENARIOS OA-68): the answer of
// POST /api/v1/tasks/{id}/go and /cancel and an entry of GET /api/v1/confirmations.
type Confirmation struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Task      string    `json:"task"`
	ExpiresAt time.Time `json:"expires_at"`
	// RequestedAt and RequestedBy say when and from which surface it was first asked.
	RequestedAt time.Time `json:"requested_at"`
	RequestedBy string    `json:"requested_by"`
	// Status is pending or expired; only the snapshot lists an expired one (SCENARIOS UT-4).
	Status string `json:"status"`
	// Reason, Replacement and Cascade are a cancel's options; empty for a go.
	Reason      string `json:"reason,omitempty"`
	Replacement string `json:"replacement,omitempty"`
	Cascade     bool   `json:"cascade,omitempty"`
	// Created is set on the answer of go and cancel only: false when an identical pending request was returned.
	Created *bool `json:"created,omitempty"`
	// Project to Danger say in words what approving does (SCENARIOS UT-16).
	Project    string                  `json:"project"`
	TaskTitle  string                  `json:"task_title"`
	PR         int                     `json:"pr,omitempty"`
	Title      string                  `json:"title"`
	Effects    []string                `json:"effects"`
	Dependents []ConfirmationDependent `json:"dependents"`
	Verb       string                  `json:"verb"`
	Danger     bool                    `json:"danger"`
}

// ConfirmationDependent is a task that waits for the task of a confirmation.
type ConfirmationDependent struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Project string `json:"project"`
}

// ConfirmSession is the answer of GET /api/v1/confirmations/session: may this browser approve (SCENARIOS UT-17).
type ConfirmSession struct {
	Unlocked bool       `json:"unlocked"`
	Until    *time.Time `json:"until,omitempty"`
}

// Confirmations is the answer of GET /api/v1/confirmations: the pending ones, newest first.
type Confirmations struct {
	Confirmations []Confirmation `json:"confirmations"`
}

// ConfirmSessionRequest is the body of POST /api/v1/confirmations/session: the confirm token the owner typed into the
// web UI, exchanged for the confirm session cookie (SCENARIOS OA-79).
type ConfirmSessionRequest struct {
	Token string `json:"token"`
}
