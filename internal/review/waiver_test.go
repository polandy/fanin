package review_test

import (
	"context"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS OC-20
func TestReviewWaiversOC20(t *testing.T) {
	run := func(t *testing.T, ws []review.Waiver) string {
		t.Helper()
		rr := testutil.NewRecordingRunner(t)
		scriptOK(rr, testutil.Reply{Stdout: okJSON})
		f := newForge(nil, []forge.Comment{comment(9, readyBody)})
		req := request()
		req.Waivers = ws
		if _, err := newSetup(rr, f).reviewer().Review(context.Background(), req); err != nil {
			t.Fatalf("Review: %v", err)
		}
		return promptOf(t, rr, 0)
	}
	t.Run("OC-20_an_owner_waiver_reaches_the_review_prompt_so_the_finding_is_no_blocker_again", func(t *testing.T) {
		prompt := run(t, []review.Waiver{{Question: "Waive the test-first commit order?", Answer: "Waive it"}})
		i, cl := strings.Index(prompt, review.WaiversHeader), strings.Index(prompt, claimsHeader)
		if i < 0 || cl < i {
			t.Fatalf("prompt lacks the waivers part before the claims:\n%s", prompt)
		}
		for _, want := range []string{"Waive the test-first commit order?", "Waive it", "not a blocker"} {
			if !strings.Contains(prompt[i:cl], want) {
				t.Errorf("waivers lack %q:\n%s", want, prompt[i:cl])
			}
		}
	})
	t.Run("OC-20_no_waiver_adds_no_waivers_part", func(t *testing.T) {
		if prompt := run(t, nil); strings.Contains(prompt, review.WaiversHeader) {
			t.Errorf("prompt has a waivers part without a waiver:\n%s", prompt)
		}
	})
}
