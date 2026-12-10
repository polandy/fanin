package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
)

// DiffSizes counts the lines a PR changes; nil records no diff size on the merged event (SCENARIOS SF-43).
type DiffSizes interface {
	// DiffLines counts the added and removed lines of PR pr of p.
	DiffLines(ctx context.Context, p config.Project, pr int) (int, error)
}
