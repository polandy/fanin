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

// diffLines sizes the merged PR of j; a diff that cannot be read is logged and left out, never a failed merge.
func (s *Scheduler) diffLines(ctx context.Context, j mergeJob) (int, bool) {
	if s.d.DiffSizes == nil || j.pr == 0 {
		return 0, false
	}
	n, err := s.d.DiffSizes.DiffLines(ctx, j.p, j.pr)
	if err != nil {
		s.logFor(j.p.Name, j.run.TaskID, j.run.ID).WarnContext(ctx, "sched: diff size of the merged PR unreadable", "pr", j.ref(), "err", err)
		return 0, false
	}
	return n, true
}
