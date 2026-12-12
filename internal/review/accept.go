package review

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
)

// AcceptText is the fanin/review description of a head whose open blockers the owner accepted as they are (OC-50).
const AcceptText = "ready: the owner accepted the open blockers as they are, no new review"

// Accept posts fanin/review success on head of repo for an owner's acceptance, without a review run.
func Accept(ctx context.Context, f Forge, repo, head string) error {
	st := forge.Status{Repo: repo, SHA: head, Context: gate.ReviewContext, State: forge.StatusSuccess,
		Description: AcceptText}
	if err := f.PostStatus(ctx, st); err != nil {
		return fmt.Errorf("review: post %s on %s@%s after the owner's acceptance: %w", gate.ReviewContext, repo, head, err)
	}
	return nil
}
