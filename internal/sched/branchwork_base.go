package sched

import (
	"context"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// headRev names a worktree's checked-out commit.
const headRev = "HEAD"

// MergeBases reads the commit a worktree's branch and the base branch share; an optional part of a BranchWork.
type MergeBases interface {
	MergeBase(ctx context.Context, p config.Project, tree string) (string, error)
}

// BaseChecks is what a FailLogs may also offer: the checks of a commit, such as a PR's merge base.
type BaseChecks interface {
	ChecksOn(ctx context.Context, p config.Project, sha string) ([]forge.Check, error)
}

// MergeBase is the merge base of tree's HEAD and the project's base branch on origin.
func (g GitBranchWork) MergeBase(ctx context.Context, p config.Project, tree string) (string, error) {
	out, err := g.git(ctx, tree, "merge-base", headRev, "origin/"+p.Base)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
