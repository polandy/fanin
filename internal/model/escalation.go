package model

import (
	"fmt"
	"strconv"
	"time"
)

// EscalationReason says why a task moved up its model_ladder (SCENARIOS MC-9, MC-10).
type EscalationReason string

// The escalation reasons.
const (
	// EscalateFixRounds is a run that spent budgets.fix_rounds_per_run.
	EscalateFixRounds EscalationReason = "fix_rounds"
	// EscalateReviewNotReady is a run whose review said not ready for the second time.
	EscalateReviewNotReady EscalationReason = "review_not_ready"
)

// AllEscalationReasons lists every EscalationReason.
var AllEscalationReasons = []EscalationReason{EscalateFixRounds, EscalateReviewNotReady}

// The attrs of a model_escalated event; from and to are the models, AttrFrom is shared.
const (
	// AttrTo is the model a model_escalated moved the task to.
	AttrTo = "to"
	// AttrModelLevel is the ladder level a model_escalated moved the task to.
	AttrModelLevel = "model_level"
)

// RuleLadderPrefix leads the model rule of a ladder choice; the level follows (SCENARIOS MC-9).
const RuleLadderPrefix = "ladder:"

// LadderRule is the model rule of ladder level level.
func LadderRule(level int) string { return RuleLadderPrefix + strconv.Itoa(level) }

// DescribeEscalation is the detail of a model_escalated event.
func DescribeEscalation(from, to string, level int, why EscalationReason) string {
	return fmt.Sprintf("model %s -> %s (ladder level %d): %s", from, to, level, why)
}

// EscalationRow is one model_escalated event as the stats read it; Level is the ladder level it reached.
type EscalationRow struct {
	TaskID  TaskID
	Project string
	Level   string
	At      time.Time
}
