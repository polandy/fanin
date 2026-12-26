package review_test

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS SC-62
func TestReviewOutsideScopeSC62(t *testing.T) {
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	req := request()
	req.Scope = review.OutsideScope{Files: []string{"cmd/other.go"}, Task: "add the widget"}
	if _, err := newSetup(rr, newForge(nil, []forge.Comment{comment(9, readyBody)})).reviewer().Review(t.Context(), req); err != nil {
		t.Fatalf("Review: %v", err)
	}
	prompt := promptOf(t, rr, 0)
	i, cl := strings.Index(prompt, review.OutsideHeader), strings.Index(prompt, claimsHeader)
	if i < 0 || cl < i {
		t.Fatalf("prompt lacks the files outside before the worker's claims:\n%s", prompt)
	}
	if part := prompt[i:cl]; !strings.Contains(part, `"cmd/other.go"`) || !strings.Contains(part, "add the widget") {
		t.Errorf("part names neither the file nor the task:\n%s", part)
	}
}
