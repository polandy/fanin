package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// branchOpener is the forge client that opens the PR of a pushed branch (SCENARIOS GT-1).
type branchOpener interface {
	OpenBranch(ctx context.Context, repo, base, branch string) (int, bool, error)
}

// OpenBranch opens, or reuses, the PR of branch on p's Gitea forge.
func (f *forges) OpenBranch(ctx context.Context, p config.Project, branch string) (int, bool, error) {
	client, err := f.res.Require(p.Name, forge.KindGitea)
	if err != nil {
		return 0, false, err
	}
	bo, ok := client.(branchOpener)
	if !ok {
		return 0, false, fmt.Errorf("%w: the forge client of %s cannot open a PR for a pushed branch", forge.ErrInvalidRequest, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return 0, false, err
	}
	return bo.OpenBranch(ctx, repo, p.Base, branch)
}
