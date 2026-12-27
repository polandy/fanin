package review_test

import (
	"sync"
	"testing"

	"github.com/polandy/fanin/internal/review"
)

// Reviews of several PRs run side by side and each checks its blocks against the schema; -race catches a shared write.
// see SCENARIOS OC-49
func TestSchemaCheckIsSafeSideBySideOC49(t *testing.T) {
	const reviews = 16
	body := "```" + review.BlockersFence + "\n[]\n```\n\n```" + review.FindingsFence + "\n[]\n```\n"
	var wg sync.WaitGroup
	for range reviews {
		wg.Go(func() {
			if _, err := review.ParseBlockers(body, true); err != nil {
				t.Errorf("ParseBlockers: %v", err)
			}
			if _, err := review.ParseFindings(body); err != nil {
				t.Errorf("ParseFindings: %v", err)
			}
		})
	}
	wg.Wait()
}
