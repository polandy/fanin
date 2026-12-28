package review_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/runtime/testutil"
)

// see SCENARIOS GH-123
func TestReviewEvidenceOfStoppedCI(t *testing.T) {
	const stoppedRun, foreignRun = 7, 8
	for _, tc := range []struct {
		name string
		run  int64
		want string
		logs int
	}{
		{"GH-123_a_check_fanind_cancelled_is_pending_and_reads_no_log", stoppedRun, "e2e: pending", 0},
		{"GH-124_a_check_somebody_else_cancelled_stays_cancelled", foreignRun, "e2e: cancelled", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := testutil.NewRecordingRunner(t)
			scriptOK(rr, testutil.Reply{Stdout: okJSON})
			f := newForge(nil, []forge.Comment{comment(9, readyBody)})
			f.ci = []forge.Check{{Name: "e2e", State: forge.CheckCancelled, RunID: tc.run, UpdatedAt: start}}
			req := request()
			runs := []forge.RunAttempt{{ID: stoppedRun, Attempt: 1}}
			req.Stopped = gate.StoppedHeads{{Head: "newer", All: runs, At: start}, {Head: headSHA, All: runs, Runs: runs,
				At: start.Add(-time.Minute)}}
			if _, err := newSetup(rr, f).reviewer().Review(context.Background(), req); err != nil {
				t.Fatalf("Review: %v", err)
			}
			if prompt := promptOf(t, rr, 0); !strings.Contains(prompt, tc.want) {
				t.Errorf("evidence lacks %q:\n%s", tc.want, prompt)
			}
			if f.logCalls != tc.logs {
				t.Errorf("failed logs read %d times, want %d", f.logCalls, tc.logs)
			}
		})
	}
}
