package wire

import "time"

// Why is the answer of GET /api/v1/tasks/{id}/why: the one reason that holds a task (SCENARIOS BR-12, ST-7).
type Why struct {
	// ReasonCode is a model.WhyCode.
	ReasonCode string `json:"reason_code"`
	// Sentence names the reason in one sentence.
	Sentence string `json:"sentence"`
	// Since is when the reason began to hold.
	Since time.Time `json:"since"`
	// Gate is the snapshot's gate object of a gating task; absent for any other.
	Gate *Gate `json:"gate,omitempty"`
	// NextLook is when the armed gate timer of a gating task is due; absent when none is armed.
	NextLook *time.Time `json:"next_look,omitempty"`
}
