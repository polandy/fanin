package model

import "testing"

func TestClassifyCI(t *testing.T) {
	for _, tc := range []struct {
		name       string
		check      string
		conclusion CIConclusion
		want       CIReason
	}{
		{"green_has_no_reason", "go test", CIConclusionSuccess, ""},
		{"test", "unit-tests", CIConclusionFailure, CIReasonTest},
		{"lint", "golangci-lint", CIConclusionFailure, CIReasonLint},
		{"build", "Build (linux)", CIConclusionFailure, CIReasonBuild},
		{"spec_guard_before_test", "scenario-check", CIConclusionFailure, CIReasonSpecGuard},
		{"infra", "runner setup", CIConclusionFailure, CIReasonInfra},
		{"unmatched_is_other", "deploy-preview", CIConclusionFailure, CIReasonOther},
		{"cancelled_is_timeout", "unit-tests", CIConclusionCancelled, CIReasonTimeout},
	} {
		t.Run("CI-2_"+tc.name, func(t *testing.T) {
			if got := ClassifyCI(tc.check, tc.conclusion); got != tc.want {
				t.Errorf("ClassifyCI(%q, %q) = %q, want %q", tc.check, tc.conclusion, got, tc.want)
			}
		})
	}
}

func TestRevertOf(t *testing.T) {
	for _, tc := range []struct {
		name, title string
		pr          int
		ok          bool
	}{
		{"revert_of_a_squash_title", `Revert "feat(web): x (#270)"`, 270, true},
		{"no_pr_number", `Revert "feat: x"`, 0, false},
		{"not_a_revert", "feat: x (#270)", 0, false},
		{"a_later_number_wins", `Revert "fix: undo #3 (#9)"`, 9, true},
	} {
		t.Run("CI-4_"+tc.name, func(t *testing.T) {
			pr, ok := RevertOf(tc.title)
			if pr != tc.pr || ok != tc.ok {
				t.Errorf("RevertOf(%q) = %d, %v; want %d, %v", tc.title, pr, ok, tc.pr, tc.ok)
			}
		})
	}
}
