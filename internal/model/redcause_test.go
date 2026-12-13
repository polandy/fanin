package model_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// The check names and gate the red-cause tests use.
const (
	checkLint  = "lint"
	checkTest  = "test"
	checkBuild = "build"
	gateGitHub = "github"
)

// TestRC1ClassifyRed pins the cause key each red verdict gets from its reason, check names and text (SCENARIOS RC-1).
func TestRC1ClassifyRed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason model.GateReason
		checks []string
		text   string
		want   model.RedCause
	}{
		{"lint check", model.ReasonCIRed, []string{checkLint}, "", model.RedLint},
		{"golangci step", model.ReasonCIRed, []string{checkBuild}, "build / golangci-lint: unused var", model.RedLint},
		{"coverage check", model.ReasonCIRed, []string{"coverage"}, "", model.RedCoverage},
		{"coverage ratchet text", model.ReasonCIRed, []string{"ci"}, "ci / make ci-coverage: total 71.2% below ratchet 72%", model.RedCoverage},
		{"scope check", model.ReasonCIRed, []string{"scope"}, "", model.RedScope},
		{"allowed_paths text", model.ReasonCIRed, []string{"guard"}, "guard / check: file outside allowed_paths", model.RedScope},
		{"commit order", model.ReasonCIRed, []string{"commit-order"}, "", model.RedCommitOrder},
		{"test-first text", model.ReasonCIRed, []string{"history"}, "history / check: test-first order broken", model.RedCommitOrder},
		{"screenshots", model.ReasonCIRed, []string{"screenshots"}, "", model.RedScreenshots},
		{"e2e", model.ReasonCIRed, []string{"e2e (chromium)"}, "", model.RedE2E},
		{"playwright text", model.ReasonCIRed, []string{"ui"}, "ui / npx playwright test: 2 failed", model.RedE2E},
		{"integration", model.ReasonCIRed, []string{"integration"}, "", model.RedE2E},
		{"unit test", model.ReasonCIRed, []string{checkTest}, "", model.RedTest},
		{"name beats text", model.ReasonCIRed, []string{checkLint, "render"}, "render / npm test: 1 failed", model.RedLint},
		{"priority over order", model.ReasonCIRed, []string{checkTest, "commit-order"}, "", model.RedCommitOrder},
		{"unknown check", model.ReasonCIRed, []string{"flake"}, "flake / nix flake check: hash mismatch", model.RedOther},
		{"cancelled run", model.ReasonCIRed, []string{checkTest}, "test / run: The operation was canceled.", model.RedInfra},
		{"rate limit", model.ReasonCIRed, []string{checkLint}, "lint / setup-go: API rate limit exceeded", model.RedInfra},
		{"runner lost", model.ReasonCIRed, []string{checkTest}, "test: The runner has received a shutdown signal", model.RedInfra},
		{"network", model.ReasonCIRed, []string{checkLint}, "lint / go mod download: dial tcp: i/o timeout", model.RedInfra},
		{"conflict", model.ReasonConflict, nil, "RED: CONFLICTING", model.RedConflict},
		{"behind", model.ReasonBehind, nil, "", model.RedConflict},
		{"review", model.ReasonReviewNotReady, nil, "RED: review not ready", model.RedReview},
		{"verify", model.ReasonVerifyFailed, nil, "", model.RedVerify},
		{"checks pending", model.ReasonChecksPending, nil, "RED: required checks never started", model.RedInfra},
		{"closed", model.ReasonClosed, nil, "", model.RedOther},
		{"guarded path", model.ReasonGuardedPath, nil, "", model.RedOther},
		{"no reason, conflict text", "", nil, "RED: CONFLICTING", model.RedConflict},
		{"no reason, failed checks", "", []string{"coverage"}, "RED: failed: coverage", model.RedCoverage},
		{"no reason, review text", "", nil, "RED: review not ready: missing docs", model.RedReview},
		{"no reason, nothing", "", nil, "RED", model.RedOther},
	} {
		t.Run("RC-1_"+tc.name, func(t *testing.T) {
			if got := model.ClassifyRed(tc.reason, tc.checks, tc.text); got != tc.want {
				t.Errorf("ClassifyRed(%q, %q, %q) = %q, want %q", tc.reason, tc.checks, tc.text, got, tc.want)
			}
		})
	}
}

// TestRC1RedCauseOf reads the stored key, derives it for an old verdict and skips what is not a red verdict.
func TestRC1RedCauseOf(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	record := func(v model.GateVerdict) string {
		t.Helper()
		d, err := v.Detail()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	red := model.GateVerdict{Gate: gateGitHub, State: model.VerdictRed, PR: 7, Red: []string{checkLint},
		Summary: "RED: failed: lint", At: at}
	for _, tc := range []struct {
		name   string
		ev     model.Event
		want   model.RedCause
		wantOK bool
	}{
		{"stored key wins", model.Event{Type: model.EventGateVerdict, Detail: record(red),
			Attrs: model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(model.ReasonCIRed),
				model.AttrRedCause: string(model.RedScope)}}, model.RedScope, true},
		{"old red verdict derived", model.Event{Type: model.EventGateVerdict, Detail: record(red),
			Attrs: model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(model.ReasonCIRed)}}, model.RedLint, true},
		{"old red without attrs", model.Event{Type: model.EventGateVerdict, Detail: record(red)}, model.RedLint, true},
		{"green verdict", model.Event{Type: model.EventGateVerdict, Detail: "green #7: GREEN fix",
			Attrs: model.Attrs{model.AttrVerdict: string(model.VerdictGreen)}}, "", false},
		{"unreadable detail", model.Event{Type: model.EventGateVerdict, Detail: "{broken",
			Attrs: model.Attrs{model.AttrVerdict: string(model.VerdictRed), model.AttrReason: string(model.ReasonConflict)}}, model.RedConflict, true},
		{"other event", model.Event{Type: model.EventWorkerNudged, Detail: "nudge-fix"}, "", false},
	} {
		t.Run("RC-1_"+tc.name, func(t *testing.T) {
			got, ok := model.RedCauseOf(tc.ev)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("RedCauseOf = %q, %v; want %q, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// TestRC2CountRedCauses ranks the causes by count, then by key, and keeps infra and other out of the lessons
// (SCENARIOS RC-2, RC-4).
func TestRC2CountRedCauses(t *testing.T) {
	causes := []model.RedCause{model.RedLint, model.RedInfra, model.RedInfra, model.RedInfra, model.RedCoverage,
		model.RedLint, model.RedOther, model.RedScope, model.RedCoverage, model.RedLint, model.RedConflict}
	got := model.CountRedCauses(causes)
	want := []model.RedCauseCount{{Cause: model.RedInfra, Count: 3}, {Cause: model.RedLint, Count: 3},
		{Cause: model.RedCoverage, Count: 2}, {Cause: model.RedConflict, Count: 1}, {Cause: model.RedOther, Count: 1},
		{Cause: model.RedScope, Count: 1}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("CountRedCauses (-want +got):\n%s", diff)
	}
	for _, c := range []model.RedCause{model.RedInfra, model.RedOther} {
		if c.Lesson() {
			t.Errorf("%s.Lesson() = true; it never reaches the checklist", c)
		}
	}
	if !model.RedLint.Lesson() {
		t.Error("lint.Lesson() = false; want a checklist cause")
	}
	if got := model.CountRedCauses(nil); len(got) != 0 {
		t.Errorf("CountRedCauses(nil) = %v, want none", got)
	}
}
