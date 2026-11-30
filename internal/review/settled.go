package review

import (
	"fmt"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/scope"
)

// settled refuses a PR whose head is not the gated one, one with a pending check and one without CI (SCENARIOS
// OC-13); a failed check stays evidence.
func settled(pr forge.PR, head string) error {
	if pr.HeadSHA != head {
		return fmt.Errorf("%w: %s#%d is at head %s, not the gated head %s; the gate reads it again", ErrNotSettled,
			pr.Repo, pr.Number, pr.HeadSHA, head)
	}
	ci := false
	for _, c := range pr.Checks {
		switch {
		case c.Name == gate.ReviewContext:
		case c.State == forge.CheckPending:
			return fmt.Errorf("%w: %s#%d head %s: check %s is %s; the review waits for it", ErrNotSettled, pr.Repo,
				pr.Number, head, c.Name, c.State)
		case c.Name != scope.Context:
			ci = true
		}
	}
	if !ci {
		return fmt.Errorf("%w: %s#%d head %s has no CI check yet; the review waits for one", ErrNotSettled, pr.Repo,
			pr.Number, head)
	}
	return nil
}
