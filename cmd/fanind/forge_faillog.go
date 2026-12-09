package main

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// FailedLogOn reads the tail of the failed CI step's log on commit sha of p, such as the head of its base branch (GH-58).
func (f *forges) FailedLogOn(ctx context.Context, p config.Project, sha string) (string, error) {
	client, _, err := f.res.For(p.Name)
	if err != nil {
		return "", err
	}
	fl, ok := client.(forge.FailLogs)
	if !ok {
		return "", fmt.Errorf("%w: forge %q of %s cannot read CI logs", forge.ErrInvalidRequest, p.Forge, p.Name)
	}
	repo, err := f.repo(ctx, p)
	if err != nil {
		return "", err
	}
	return fl.FailedLog(ctx, repo, sha, forge.FailLogMax)
}
