package review_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/review"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// TestReviewPromptGolden covers SCENARIOS OC-23 and OC-48: the whole prompt of the first and of a blockers-only round.
func TestReviewPromptGolden(t *testing.T) {
	for _, round := range []int{1, review.BlockersOnlyRound} {
		t.Run(fmt.Sprintf("OC-48_round_%d", round), func(t *testing.T) {
			req := request()
			req.Round = round
			_, rr, err := runReview(t, req, readyBody)
			if err != nil {
				t.Fatalf("Review: %v", err)
			}
			got := unmarked(rr.Calls()[4].Stdin)
			path := filepath.Join("testdata", fmt.Sprintf("prompt-round-%d.golden.md", round))
			if *update {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden: %v (run go test ./internal/review -update)", err)
			}
			if d := cmp.Diff(string(want), got); d != "" {
				t.Errorf("round %d prompt differs from golden (-want +got):\n%s", round, d)
			}
		})
	}
}
