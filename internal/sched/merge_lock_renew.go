package sched

import (
	"context"

	"github.com/polandy/fanin/internal/store"
)

// renewLock keeps the lease alive at half its length until the returned stop is called.
func (s *MergeQueue) renewLock(ctx context.Context, j mergeJob, req store.LockRequest) (stop func()) {
	done := make(chan struct{})
	log := s.logFor(j.p.Name, j.run.TaskID, j.run.ID)
	s.host.goCounted(ctx, log, func(ctx context.Context) {
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-s.d.Clock.After(req.Lease / 2):
			}
			if err := s.d.Store.RenewLock(ctx, req); err != nil && ctx.Err() == nil {
				log.ErrorContext(ctx, "sched: merge lock not renewed; it frees when the lease ends", "err", err)
			}
		}
	})
	return func() { close(done) }
}
