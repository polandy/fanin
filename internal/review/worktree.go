package review

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

func (r *Reviewer) addWorktree(ctx context.Context, dir, wt string, pr forge.PR) error {
	if err := r.clearLeftover(ctx, dir, wt); err != nil {
		return err
	}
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

// Sweep removes every review worktree a stopped fanind left below the clone dir, registered or not, and prunes
// git's worktree list; fanind runs it once per project at start (SCENARIOS OC-38).
func Sweep(ctx context.Context, runner runtime.Runner, dir string) error {
	r := &Reviewer{runner: runner}
	entries, err := os.ReadDir(filepath.Join(dir, worktreeDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("review: read the worktrees of %s: %w; check the clone's permissions", dir, err)
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), worktreePrefix) {
			if err := r.clearWorktree(ctx, dir, filepath.Join(dir, worktreeDir, e.Name())); err != nil {
				return err
			}
		}
	}
	return r.git(ctx, dir, nil, "worktree", "prune")
}

// clearWorktree removes the worktree at wt; a directory git has not registered is deleted, the prune after it drops
// a registration without one.
func (r *Reviewer) clearWorktree(ctx context.Context, dir, wt string) error {
	rmErr := r.git(ctx, dir, nil, "worktree", "remove", "--force", wt)
	if err := os.RemoveAll(wt); err != nil {
		return fmt.Errorf("review: delete the leftover worktree %s: %w; delete it by hand", wt, errors.Join(err, rmErr))
	}
	return nil
}

// clearLeftover clears a worktree a restart left at wt before the review adds its own there (SCENARIOS OC-38).
func (r *Reviewer) clearLeftover(ctx context.Context, dir, wt string) error {
	if _, err := os.Stat(wt); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := r.clearWorktree(ctx, dir, wt); err != nil {
		return err
	}
	return r.git(ctx, dir, nil, "worktree", "prune")
}

// ClearWorktree removes the worktree a review of PR number cut off by a restart left below the clone dir and prunes
// git's worktree list; none there runs nothing (SCENARIOS RP-22).
func ClearWorktree(ctx context.Context, runner runtime.Runner, dir string, number int) error {
	r := &Reviewer{runner: runner}
	return r.clearLeftover(ctx, dir, Worktree(dir, number))
}
