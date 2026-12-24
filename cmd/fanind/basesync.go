package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// baseSync is p's forge client as a forge.BaseSync, with p's repo.
func (f *forges) baseSync(ctx context.Context, p config.Project) (forge.BaseSync, string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, "", err
	}
	bs, ok := client.(forge.BaseSync)
	if !ok {
		return nil, "", fmt.Errorf("%w: the forge of %s cannot compare a head with its base", forge.ErrInvalidRequest,
			p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, "", err
	}
	return bs, repo, nil
}

// Behind counts the commits of p's base that head of PR pr lacks (SCENARIOS MG-29).
func (f *forges) Behind(ctx context.Context, p config.Project, _ int, head string) (int, error) {
	bs, repo, err := f.baseSync(ctx, p)
	if err != nil {
		return 0, err
	}
	diff, err := bs.BaseAhead(ctx, repo, p.Base, head)
	if err != nil {
		return 0, err
	}
	return diff.Commits, nil
}

// UpdateBranch merges p's base into the branch of PR pr and returns the merge commit, "" when the forge names none
// (SCENARIOS MG-29, MG-43).
func (f *forges) UpdateBranch(ctx context.Context, p config.Project, pr int, head string) (string, error) {
	bs, repo, err := f.baseSync(ctx, p)
	if err != nil {
		return "", err
	}
	return bs.UpdateBranch(ctx, repo, pr, head)
}
