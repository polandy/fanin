package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
)

// PRChanges lists the paths PR pr of p changes (SCENARIOS CH-25).
type PRChanges interface {
	PRFiles(ctx context.Context, p config.Project, pr int) ([]string, error)
}
