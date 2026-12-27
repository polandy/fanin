package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// TestReviewRoundPrompt covers SCENARIOS OC-48: from the third review the prompt asks for blockers only.
func TestReviewRoundPrompt(t *testing.T) {
	for _, tc := range []struct {
		round int
		only  bool
	}{{0, false}, {1, false}, {2, false}, {review.BlockersOnlyRound, true}, {review.BlockersOnlyRound + 2, true}} {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Round = tc.round
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), req); err != nil {
			t.Fatalf("OC-48: round %d: Review: %v", tc.round, err)
		}
		rr.Done()
		got := strings.Contains(string(rr.Calls()[4].Stdin), review.BlockersOnlyNote)
		if got != tc.only {
			t.Errorf("OC-48: round %d: blockers-only note in the prompt = %v, want %v", tc.round, got, tc.only)
		}
	}
}

// TestReviewSchema covers SCENARIOS OC-49: output that breaks the review schema is retried once with the schema
// error, then fails with a readable reason.
func TestReviewSchema(t *testing.T) {
	bad := strings.Replace(notReadyBody, `"class":"must-fix"`, `"class":"bogus"`, 1)
	t.Run("OC-49_retried_once_with_the_schema_error", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, bad)}, []forge.Comment{comment(9, notReadyBody)})
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), request()); err != nil {
			t.Fatalf("OC-49: Review: %v", err)
		}
		rr.Done()
		second := string(rr.Calls()[5].Stdin)
		if !strings.Contains(second, review.CorrectionNote) || !strings.Contains(second, "schema") ||
			!strings.Contains(second, "class") {
			t.Errorf("OC-49: retry prompt does not carry the schema error: %q", second)
		}
	})
	t.Run("OC-49_not_ready_logs_the_reason_after_the_retry", func(t *testing.T) {
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON}, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, bad)})
		logs := captureLog(t)
		got, err := newSetup(rr, f).reviewer().Review(context.Background(), request())
		if err != nil || got.Verdict != review.NotReady {
			t.Errorf("OC-49: Review = %+v, %v; want not ready", got, err)
		}
		if l := logs.String(); !strings.Contains(l, review.HeldPosted) || !strings.Contains(l, "schema") ||
			!strings.Contains(l, "2 tries") {
			t.Errorf("OC-49: log %q lacks the schema error after 2 tries", l)
		}
	})
}
