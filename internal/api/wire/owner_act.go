package wire

import "time"

// The page size of GET /api/v1/owner/acts.
const (
	OwnerActsSize = 20
	OwnerActsMax  = 100
)

// OwnerAct is one thing the owner decided, in one sentence (SCENARIOS UT-14).
type OwnerAct struct {
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
	Task    string    `json:"task,omitempty"`
	Project string    `json:"project,omitempty"`
}

// OwnerActs is the answer of GET /api/v1/owner/acts: the acts, newest first.
type OwnerActs struct {
	Acts []OwnerAct `json:"acts"`
	// NextBefore is the event sequence of the last act served, set only when older acts exist.
	NextBefore int64 `json:"next_before,omitempty"`
}
