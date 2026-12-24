package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/sched"
)

var _ sched.BotMerges = (*forges)(nil)

// autoMerges returns the client and repo of p, or forge.ErrNoAutoMerges for a forge that cannot restore a setting.
func (f *forges) autoMerges(ctx context.Context, p config.Project) (forge.AutoMerges, string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return nil, "", err
	}
	am, ok := client.(forge.AutoMerges)
	if !ok {
		return nil, "", fmt.Errorf("%w: forge %q of project %s", forge.ErrNoAutoMerges, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	return am, repo, err
}

// BotPRs lists the open PRs of p a bot opened (SCENARIOS MG-38).
func (f *forges) BotPRs(ctx context.Context, p config.Project) ([]forge.BotPR, error) {
	am, repo, err := f.autoMerges(ctx, p)
	if err != nil {
		return nil, err
	}
	return am.BotPRs(ctx, repo)
}

// DisableAutoMerge switches auto-merge off on PR pr of p (SCENARIOS MG-38).
func (f *forges) DisableAutoMerge(ctx context.Context, p config.Project, pr int) error {
	am, repo, err := f.autoMerges(ctx, p)
	if err != nil {
		return err
	}
	return am.DisableAutoMerge(ctx, repo, pr)
}

// RestoreAutoMerge sets the auto-merge of PR pr of p again (SCENARIOS MG-38).
func (f *forges) RestoreAutoMerge(ctx context.Context, p config.Project, pr int, set forge.AutoMerge) error {
	am, repo, err := f.autoMerges(ctx, p)
	if err != nil {
		return err
	}
	return am.RestoreAutoMerge(ctx, repo, pr, set)
}
