package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// PRDiffLines counts the lines PR pr of p changes: the added and removed lines of its hunks (SCENARIOS SF-50).
func (f *forges) PRDiffLines(ctx context.Context, p config.Project, pr int) (int64, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return 0, err
	}
	pf, ok := client.(forge.Patches)
	if !ok {
		return 0, fmt.Errorf("the forge of project %s cannot read PR diffs", p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return 0, err
	}
	patches, err := pf.Patches(ctx, repo, pr)
	if err != nil {
		return 0, err
	}
	return forge.ChangedLines(patches), nil
}
