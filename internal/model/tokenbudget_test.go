package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestOverBudget(t *testing.T) {
	for _, tc := range []struct {
		name           string
		tokens, median int64
		want           []BudgetLevel
	}{
		{"AW-61_below_3x", 299, 100, nil},
		{"AW-61_at_3x", 300, 100, []BudgetLevel{BudgetLevel3x}},
		{"AW-61_between_the_levels", 599, 100, []BudgetLevel{BudgetLevel3x}},
		{"AW-61_at_6x", 600, 100, []BudgetLevel{BudgetLevel3x, BudgetLevel6x}},
		{"AW-61_no_median_measures_nothing", 600, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := OverBudget(tc.tokens, tc.median); !cmp.Equal(got, tc.want) {
				t.Errorf("OverBudget(%d, %d) = %v, want %v", tc.tokens, tc.median, got, tc.want)
			}
		})
	}
}
