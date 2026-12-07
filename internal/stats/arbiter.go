package stats

import (
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ArbiterOutcome is what an arbiter row records.
type ArbiterOutcome string

// The arbiter outcomes.
const (
	// ArbiterRaised is a question raised from an arbiter ruling.
	ArbiterRaised ArbiterOutcome = "raised"
	// ArbiterAgreed is an owner answer that matched the recommended option.
	ArbiterAgreed ArbiterOutcome = "agreed"
	// ArbiterDiffered is an owner answer that differed from it.
	ArbiterDiffered ArbiterOutcome = "differed"
)

// ArbiterRow is one arbiter question raised or one owner answer to it.
type ArbiterRow struct {
	TaskID  model.TaskID
	Project string
	Outcome ArbiterOutcome
	At      time.Time
}

// arbiter marks the measures over the arbiter questions and their answers.
func (m Measure) arbiter() bool {
	return m == MeasureArbiterRulings || m == MeasureArbiterAnswered || m == MeasureArbiterAgreed ||
		m == MeasureArbiterAgreement
}
