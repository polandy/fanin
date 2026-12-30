package review

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// prReader reads a PR.
type prReader interface {
	PR(ctx context.Context, repo string, number int) (forge.PR, error)
}

// readHead reads the PR and refuses a head fanin cannot pass to git safely.
func readHead(ctx context.Context, f prReader, repo string, number int) (forge.PR, error) {
	pr, err := f.PR(ctx, repo, number)
	if err != nil {
		return forge.PR{}, fmt.Errorf("review: read %s#%d: %w", repo, number, err)
	}
	switch {
	case pr.State != forge.StateOpen:
		return forge.PR{}, fmt.Errorf("%w: %s#%d is %s; only an open PR is reviewed", forge.ErrNotOpen, repo,
			number, pr.State)
	case !shaPattern.MatchString(pr.HeadSHA):
		return forge.PR{}, fmt.Errorf("%w: %s#%d head SHA %q is no hex SHA; re-read the PR", ErrUnreadable,
			repo, number, pr.HeadSHA)
	case pr.HeadBranch == "" || strings.HasPrefix(pr.HeadBranch, "-"):
		return forge.PR{}, fmt.Errorf("%w: %s#%d head branch %q; re-read the PR", ErrUnreadable, repo,
			number, pr.HeadBranch)
	case pr.BaseBranch == "" || strings.HasPrefix(pr.BaseBranch, "-"):
		return forge.PR{}, fmt.Errorf("%w: %s#%d base branch %q; re-read the PR", ErrUnreadable, repo,
			number, pr.BaseBranch)
	}
	return pr, nil
}

// settled refuses a PR whose head is not the gated one (SCENARIOS OC-13); it waits for no check, as the scheduler
// orders the review against CI (OC-40).
func settled(pr forge.PR, head string) error {
	if pr.HeadSHA != head {
		return fmt.Errorf("%w: %s#%d is at head %s, not the gated head %s; the gate reads it again", ErrNotSettled,
			pr.Repo, pr.Number, pr.HeadSHA, head)
	}
	return nil
}
