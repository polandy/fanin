package model

import (
	"errors"
	"testing"
	"time"
)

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

func TestCICodes(t *testing.T) {
	t.Run("CI-5_every_conclusion_and_reason_round_trips_through_its_code", func(t *testing.T) {
		for _, c := range []CIConclusion{CIConclusionSuccess, CIConclusionFailure, CIConclusionCancelled} {
			code, err := CIConclusionCode(c)
			if err != nil {
				t.Fatal(err)
			}
			if back, err := CIConclusionOf(code); err != nil || back != c {
				t.Errorf("CIConclusionOf(%d) = %q, %v; want %q", code, back, err, c)
			}
		}
		for _, r := range []CIReason{"", CIReasonTest, CIReasonLint, CIReasonBuild, CIReasonSpecGuard, CIReasonInfra,
			CIReasonTimeout, CIReasonOther} {
			code, err := CIReasonCode(r)
			if err != nil {
				t.Fatal(err)
			}
			if back, err := CIReasonOf(code); err != nil || back != r {
				t.Errorf("CIReasonOf(%d) = %q, %v; want %q", code, back, err, r)
			}
		}
	})
	t.Run("CI-5_the_conclusions_list_in_code_order", func(t *testing.T) {
		got := CIConclusions()
		want := []CIConclusion{CIConclusionSuccess, CIConclusionFailure, CIConclusionCancelled}
		if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
			t.Errorf("CIConclusions() = %v, want %v", got, want)
		}
	})
	t.Run("CI-5_an_unknown_value_or_code_is_an_error", func(t *testing.T) {
		if _, err := CIConclusionCode("neutral"); !errors.Is(err, ErrCICode) {
			t.Errorf("CIConclusionCode(neutral) err = %v, want ErrCICode", err)
		}
		if _, err := CIConclusionOf(99); !errors.Is(err, ErrCICode) {
			t.Errorf("CIConclusionOf(99) err = %v, want ErrCICode", err)
		}
		if _, err := CIReasonCode("weird"); !errors.Is(err, ErrCICode) {
			t.Errorf("CIReasonCode(weird) err = %v, want ErrCICode", err)
		}
		if _, err := CIReasonOf(-1); !errors.Is(err, ErrCICode) {
			t.Errorf("CIReasonOf(-1) err = %v, want ErrCICode", err)
		}
	})
	t.Run("CI-5_the_detail_cutoff_is_the_UTC_midnight_before_the_window", func(t *testing.T) {
		now := time.Date(2026, 5, 10, 13, 0, 0, 0, time.UTC)
		want := time.Date(2026, 4, 10, 0, 0, 0, 0, time.UTC)
		if got := CIDetailCutoff(now); !got.Equal(want) {
			t.Errorf("CIDetailCutoff(%v) = %v, want %v", now, got, want)
		}
	})
}
