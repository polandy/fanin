package verify

import (
	"context"
	"errors"
	"os"

	"github.com/polandy/fanin/internal/skills"
)

// removeTree removes the verify worktree wt of the checkout dir and the skills directory provisioned beside it.
func (v *Verifier) removeTree(ctx context.Context, dir, wt string) error {
	return errors.Join(v.git(ctx, dir, nil, "worktree", "remove", "--force", wt), os.RemoveAll(skills.Dir(wt)))
}
