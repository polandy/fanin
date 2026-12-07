package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/store"
)

// syncDeployDrain reads the deploy drain and ends it at its deadline (SCENARIOS DP-18). While it holds, the loop
// starts no worker and answers or resumes nothing by itself; deployDrainUntil is its deadline, zero when none holds.
func (s *Scheduler) syncDeployDrain(ctx context.Context) error {
	d, on, err := s.d.Store.DeployDrain(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the deploy drain: %w", err)
	}
	if !on {
		s.deployDrainUntil = time.Time{}
		return nil
	}
	if s.d.Clock.Now().Before(d.Until) {
		s.deployDrainUntil = d.Until
		return nil
	}
	if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.EndDeployDrain(ctx, store.DeployDrainExpired)
	}); err != nil {
		return fmt.Errorf("sched: end the deploy drain: %w", err)
	}
	s.deployDrainUntil = time.Time{}
	s.d.Log.InfoContext(ctx, "sched: deploy drain expired, new work starts again")
	return nil
}
