package review_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/review"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS SP-39
func TestReviewRunsInTheRunsTempDir(t *testing.T) {
	const dir = "/srv/tmp/fanin-run-1000/a1-run-1"
	rr := testutil.NewRecordingRunner(t)
	scriptOK(rr, testutil.Reply{Stdout: okJSON})
	s := newSetup(rr, newForge(nil, []forge.Comment{comment(9, readyBody)}))
	req := request()
	req.TempDir = dir
	if _, err := s.reviewer().Review(context.Background(), req); err != nil {
		t.Fatalf("Review: %v", err)
	}
	rr.Done()
	want := []string{review.LFSSkipEnv, "TMPDIR=" + dir, "CLAUDE_CODE_TMPDIR=" + dir}
	if diff := cmp.Diff(want, rr.Calls()[4].Env); diff != "" {
		t.Errorf("claude env (-want +got):\n%s", diff)
	}
}
