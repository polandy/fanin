package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/runtime"
)

// Remove removes the worktree at path for the reaper: one git no longer lists is gone and nil, a dirty one ErrDirty,
// one with commits no remote-tracking branch has ErrUnpushed; each refusal leaves it as it was (SCENARIOS SW-6, SW-9).
func (m *Maker) Remove(ctx context.Context, p config.Project, path string) error {
	lock := m.lock(p.Path)
	lock.Lock()
	defer lock.Unlock()
	listed, err := m.listed(ctx, p, path)
	if err != nil || !listed {
		return err
	}
	res, err := m.gitIn(ctx, p, path, "status", "--porcelain")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(res.Stdout)) != "" {
		return fmt.Errorf("%w: project %s: %s has uncommitted files; commit or discard them, or remove it with "+
			"`git worktree remove --force %s`", ErrDirty, p.Name, path, path)
	}
	if err := m.pushed(ctx, p, path, "HEAD"); err != nil {
		return err
	}
	_, err = m.git(ctx, p, "worktree", "remove", path)
	return err
}

// RemoveDetached force-removes the detached worktree at path, such as a review's, and prunes; a directory git does
// not list is deleted, gone is nil.
func (m *Maker) RemoveDetached(ctx context.Context, p config.Project, path string) error {
	lock := m.lock(p.Path)
	lock.Lock()
	defer lock.Unlock()
	listed, err := m.listed(ctx, p, path)
	if err != nil {
		return err
	}
	if listed {
		if _, err := m.git(ctx, p, "worktree", "remove", "--force", path); err != nil {
			return err
		}
	}
	if _, err := m.git(ctx, p, "worktree", "prune"); err != nil {
		return err
	}
	if listed {
		return nil
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("worktree: project %s: delete the leftover directory %s: %w; remove it by hand", p.Name,
			path, err)
	}
	return nil
}

// DeleteBranch deletes the local branch for the reaper: a missing one is nil, one with commits no remote-tracking
// branch has ErrUnpushed, one a worktree has checked out ErrGit.
func (m *Maker) DeleteBranch(ctx context.Context, p config.Project, branch string) error {
	lock := m.lock(p.Path)
	lock.Lock()
	defer lock.Unlock()
	_, err := m.git(ctx, p, "show-ref", "--verify", "--quiet", headsRef+branch)
	var exit *runtime.ExitError
	switch {
	case errors.As(err, &exit) && exit.Code == showRefMissing:
		return nil
	case err != nil:
		return err
	}
	if err := m.pushed(ctx, p, p.Path, headsRef+branch); err != nil {
		return err
	}
	_, err = m.git(ctx, p, "branch", "-D", branch)
	return err
}

// listed reports whether git lists a worktree at path.
func (m *Maker) listed(ctx context.Context, p config.Project, path string) (bool, error) {
	res, err := m.git(ctx, p, "worktree", "list", "--porcelain")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(res.Stdout), "\n") {
		if tree, ok := strings.CutPrefix(line, keyWorktree); ok && filepath.Clean(tree) == filepath.Clean(path) {
			return true, nil
		}
	}
	return false, nil
}

// pushed is nil when every commit of rev is on a remote-tracking branch, ErrUnpushed when one is not.
func (m *Maker) pushed(ctx context.Context, p config.Project, dir, rev string) error {
	res, err := m.gitIn(ctx, p, dir, "rev-list", "--max-count=1", rev, "--not", "--remotes")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(res.Stdout)) != "" {
		return fmt.Errorf("%w: project %s: %s in %s has commits no remote branch has; push them or delete it by hand",
			ErrUnpushed, p.Name, rev, dir)
	}
	return nil
}
