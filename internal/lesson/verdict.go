package lesson

import "github.com/polandy/fanin/internal/model"

// The numbers a merged check is judged by (SCENARIOS QL-43).
const (
	// LeakTasks is how many tasks with a finding of the rule make a check ineffective.
	LeakTasks = 2
	// MinReviewed is how many reviewed tasks without a leak make a check effective.
	MinReviewed = 30
)

// Verdict judges a check by the tasks that still got a finding of its rule and the tasks reviewed since its merge.
func Verdict(leaks, reviewed int) model.LearnVerdict {
	switch {
	case leaks >= LeakTasks:
		return model.VerdictIneffective
	case leaks == 0 && reviewed >= MinReviewed:
		return model.VerdictEffective
	}
	return model.VerdictInconclusive
}
