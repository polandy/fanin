package sched

import (
	"context"
	"time"
)

// ReconcileMaxDefer is the longest a due pass waits for unread store events before it runs on a drained snapshot
// (SCENARIOS WD-8).
const ReconcileMaxDefer = 3 * ReconcileEvery

// reconcileDeferredRan is the line of a pass that ran after a deferral.
const reconcileDeferredRan = "sched: reconcile ran after deferral"

// deferReconcile counts a pass that found unread events. Within ReconcileMaxDefer it says to wait; after that it
// drains the events read so far and reads the rows again, so the pass never acts on a state older than them.
func (s *Scheduler) deferReconcile(ctx context.Context, now time.Time, pr progress) (bool, progress, error) {
	if s.deferredSince.IsZero() {
		s.deferredSince = now
	}
	s.d.Stats.ReconcileDeferred()
	if now.Sub(s.deferredSince) < ReconcileMaxDefer {
		return false, pr, nil
	}
	if err := s.readEvents(ctx); err != nil {
		return false, pr, err
	}
	pr, err := s.readProgress(ctx)
	return err == nil, pr, err
}

// logDeferral logs a pass that ran after a deferral and ends the deferral.
func (s *Scheduler) logDeferral(ctx context.Context, now time.Time) {
	if s.deferredSince.IsZero() {
		return
	}
	s.d.Log.InfoContext(ctx, reconcileDeferredRan, "deferred", now.Sub(s.deferredSince))
	s.deferredSince = time.Time{}
}
