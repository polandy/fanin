package review

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
)

func (r *Reviewer) addWorktree(ctx context.Context, dir, wt string, pr forge.PR) error {
	if err := r.git(ctx, dir, lfsEnv, "worktree", "add", "-q", "--detach", wt, pr.HeadSHA); err != nil {
		return fmt.Errorf("%w; a stale worktree goes with git -C %s worktree remove --force %s", err, dir, wt)
	}
	return nil
}

// removeWorktree runs even when ctx is cancelled, so a shutdown leaves no worktree behind.
func (r *Reviewer) removeWorktree(ctx context.Context, dir, wt string) error {
	return r.git(context.WithoutCancel(ctx), dir, nil, "worktree", "remove", "--force", wt)
}

// releaseWorktree removes the worktree and releases its resource; one left behind stays open for the reaper.
func (r *Reviewer) releaseWorktree(ctx context.Context, dir, wt string) error {
	if err := r.removeWorktree(ctx, dir, wt); err != nil {
		return err
	}
	return r.events.ReleaseResourceAt(context.WithoutCancel(ctx), model.ResourceReviewWorktree, wt)
}

// clearLeftover releases the registered worktree a restart left at wt through the reaper's removal before the review
// registers its own; an unregistered directory stays and stops the add (SCENARIOS OC-38).
func (r *Reviewer) clearLeftover(ctx context.Context, req Request, wt string) error {
	if _, err := os.Stat(wt); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := r.events.RemoveResource(ctx, req.Project, req.Dir, model.ResourceReviewWorktree, wt); err != nil {
		return fmt.Errorf("review: release the leftover worktree %s of %s#%d: %w; remove it with git -C %s worktree "+
			"remove --force %s", wt, req.Repo, req.Number, err, req.Dir, wt)
	}
	return nil
}

// registerWorktree clears a leftover at wt, then records the worktree before it is created.
func (r *Reviewer) registerWorktree(ctx context.Context, req Request, wt string) error {
	if err := r.clearLeftover(ctx, req, wt); err != nil {
		return err
	}
	res := model.Resource{Kind: model.ResourceReviewWorktree, Locator: wt, Project: req.Project, TaskID: req.TaskID,
		RunID: req.RunID}
	if err := r.events.RegisterResource(ctx, res); err != nil {
		return fmt.Errorf("review: register the worktree %s of %s#%d before adding it: %w", wt, req.Repo,
			req.Number, err)
	}
	return nil
}
