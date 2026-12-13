package model

import "fmt"

// MinBudgetSamples is how many finished runs of a project, shape and model the ledger needs before its median
// measures a token budget (SCENARIOS AW-61).
const MinBudgetSamples = 5

// BudgetLevel is a multiple of the measured median a run's tokens crossed.
type BudgetLevel struct {
	// Name is the level in a token_over_budget event.
	Name string
	// Factor is the multiple of the median.
	Factor int64
}

// The levels of a measured token budget, lowest first.
var (
	BudgetLevel3x = BudgetLevel{Name: "3x", Factor: 3}
	BudgetLevel6x = BudgetLevel{Name: "6x", Factor: 6}
)

// BudgetLevels lists the levels, lowest first.
var BudgetLevels = []BudgetLevel{BudgetLevel3x, BudgetLevel6x}

// AllBudgetLevels lists the level names.
var AllBudgetLevels = []string{BudgetLevel3x.Name, BudgetLevel6x.Name}

// OverBudget returns the levels of tokens against median, lowest first; none while median is not positive.
func OverBudget(tokens, median int64) []BudgetLevel {
	if median <= 0 {
		return nil
	}
	var out []BudgetLevel
	for _, l := range BudgetLevels {
		if tokens >= median*l.Factor {
			out = append(out, l)
		}
	}
	return out
}

// DescribeOverBudget is the detail of a token_over_budget event.
func DescribeOverBudget(l BudgetLevel, tokens, median int64) string {
	return fmt.Sprintf("token budget %s: %d billable tokens, %d at the median of finished runs of this project, shape and model",
		l.Name, tokens, median)
}
