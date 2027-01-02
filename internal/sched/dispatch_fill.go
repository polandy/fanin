package sched

import (
	"context"

	"github.com/polandy/fanin/internal/config"
)

// dispatch fills the free slots of every project a failed step does not hold, then checks its waits-for invariants
// (SCENARIOS FP-12, FX-5, FX-6). One project at a time, in config order: what one project's fill starts never depends
// on another project's, because no host limit is shared between them.
func (s *Admission) dispatch(ctx context.Context) error {
	if _, limited := s.host.quotaUntil(); !limited {
		for _, p := range s.host.projectList() {
			if err := s.fillProject(ctx, p); err != nil {
				return err
			}
		}
	}
	return s.host.checkLiveness(ctx)
}

// fillProject fills p unless a failed step holds it; a failure holds p and is an error only when ctx ended.
func (s *Admission) fillProject(ctx context.Context, p config.Project) error {
	if s.host.errHeld(p.Name) {
		return nil
	}
	if err := s.fillChecked(ctx, p); err != nil {
		if ctx.Err() != nil {
			return err
		}
		s.host.holdProject(ctx, p.Name, s.logFor(p.Name, "", ""), err)
	}
	return nil
}
