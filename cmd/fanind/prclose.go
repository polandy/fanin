package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/prclose"
)

var _ prclose.Forge = (*forges)(nil)

// ListOpen lists the open PRs of p on its forge.
func (f *forges) ListOpen(ctx context.Context, p config.Project) ([]forge.PR, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	return client.ListOpen(ctx, repo)
}

// ClosePR closes PR number of p with comment and keeps its branch (SCENARIOS PC-1).
func (f *forges) ClosePR(ctx context.Context, p config.Project, number int, comment string) error {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return err
	}
	closer, ok := client.(forge.PRCloser)
	if !ok {
		return fmt.Errorf("%w: the forge client %T of project %s cannot close a PR; use the github or gitea forge",
			forge.ErrInvalidRequest, client, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return err
	}
	return closer.ClosePR(ctx, repo, number, comment)
}
