package lesson_test

import (
	"testing"

	"github.com/polandy/fanin/internal/lesson"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS QL-43
func TestVerdict(t *testing.T) {
	for _, tc := range []struct {
		name            string
		leaks, reviewed int
		want            model.LearnVerdict
	}{
		{"QL-43_no_leak_in_too_few_reviewed_tasks_is_inconclusive", 0, 29, model.VerdictInconclusive},
		{"QL-43_no_leak_in_enough_reviewed_tasks_is_effective", 0, 30, model.VerdictEffective},
		{"QL-43_one_leak_is_inconclusive_however_many_were_reviewed", 1, 200, model.VerdictInconclusive},
		{"QL-43_two_leaks_are_ineffective", 2, 5, model.VerdictIneffective},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lesson.Verdict(tc.leaks, tc.reviewed); got != tc.want {
				t.Errorf("Verdict(%d, %d) = %q, want %q", tc.leaks, tc.reviewed, got, tc.want)
			}
		})
	}
}
