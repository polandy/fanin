package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/sched"
)

var _ sched.WipForge = (*forges)(nil)

// OpenHeads lists the head branches of the open PRs of p.
func (f *forges) OpenHeads(ctx context.Context, p config.Project) ([]string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	prs, err := client.ListOpen(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("list the open PRs of %s: %w", repo, err)
	}
	heads := make([]string, 0, len(prs))
	for _, pr := range prs {
		heads = append(heads, pr.HeadBranch)
	}
	return heads, nil
}
