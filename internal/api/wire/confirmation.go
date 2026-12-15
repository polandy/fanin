package wire

import "time"

// Confirmation is a go or cancel that waits for the confirm token's approval (SCENARIOS OA-64): the answer of
// POST /api/v1/tasks/{id}/go and /cancel and an entry of GET /api/v1/confirmations.
type Confirmation struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Task      string    `json:"task"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Confirmations is the answer of GET /api/v1/confirmations: the pending ones, newest first.
type Confirmations struct {
	Confirmations []Confirmation `json:"confirmations"`
}
