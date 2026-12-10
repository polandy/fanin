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
}
