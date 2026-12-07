package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/store"
)

// resumeExpired resumes every project whose pause reached its deadline and records project_resumed "auto"
// (SCENARIOS FP-13).
func (s *Scheduler) resumeExpired(ctx context.Context) error {
	due, err := s.d.Store.DuePauses(ctx, s.d.Clock.Now())
	if err != nil {
		return fmt.Errorf("sched: read the expired pauses: %w", err)
	}
	for _, name := range due {
		if _, ok := s.project(name); !ok {
			continue
		}
		if err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.AutoResume(ctx, name)
		}); err != nil {
			return fmt.Errorf("sched: auto-resume %s: %w", name, err)
		}
		delete(s.stopped, name)
		s.logFor(name, "", "").InfoContext(ctx, "sched: pause expired, project resumed")
	}
	return nil
}

// nextPauseEnd is the earliest deadline of a pause on a scheduled project; zero when there is none.
func (s *Scheduler) nextPauseEnd(ctx context.Context) (time.Time, error) {
	pauses, err := s.d.Store.Pauses(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("sched: read the pauses: %w", err)
	}
	var next time.Time
	for _, p := range pauses {
		if _, ok := s.project(p.Project); !ok || p.ResumeAt.IsZero() {
			continue
		}
		next = earliest(next, p.ResumeAt)
	}
	return next, nil
}
