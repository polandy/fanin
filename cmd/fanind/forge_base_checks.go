package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// ChecksOn reads the checks on commit sha of p, such as the merge base of a PR (BR-18).
func (f *forges) ChecksOn(ctx context.Context, p config.Project, sha string) ([]forge.Check, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, err
	}
	cc, ok := client.(forge.CommitChecks)
	if !ok {
		return nil, fmt.Errorf("%w: forge %q of %s cannot read the checks of a commit", forge.ErrInvalidRequest,
			p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return nil, err
	}
	return cc.CommitChecks(ctx, repo, sha)
}
