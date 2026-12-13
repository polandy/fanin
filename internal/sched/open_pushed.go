package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
)

// OpenBranchDetail leads the question of a pushed branch whose PR the forge could not open.
const OpenBranchDetail = "open PR for pushed branch "

// BranchOpener opens, or reuses, the PR of a branch pushed to a project's repository.
type BranchOpener interface {
	// OpenBranch returns the PR number of branch against p's base; reused says an open PR already existed.
	OpenBranch(ctx context.Context, p config.Project, branch string) (number int, reused bool, err error)
}

// opensBranch reports whether a pushed report of p is answered by opening the PR; not wired yet.
func (s *Scheduler) opensBranch(config.Project) bool { return false }
