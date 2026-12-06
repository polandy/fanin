package review

import (
	"fmt"

	"github.com/polandy/fanin/internal/forge"
)

// settled refuses a PR whose head is not the gated one (SCENARIOS OC-13); it waits for no check, as the scheduler
// orders the review against CI (OC-39).
func settled(pr forge.PR, head string) error {
	if pr.HeadSHA != head {
		return fmt.Errorf("%w: %s#%d is at head %s, not the gated head %s; the gate reads it again", ErrNotSettled,
			pr.Repo, pr.Number, pr.HeadSHA, head)
	}
	return nil
}
