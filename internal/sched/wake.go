package sched

import (
	"context"
	"fmt"
	"time"
)

// nextWake returns a channel that fires at the next armed timer, reconciliation pass or retry, or nil when nothing
// is due; a held project's timers wait for its hold's end.
func (s *Scheduler) nextWake(ctx context.Context) (<-chan time.Time, error) {
	next := s.reconcileAt
	if !s.retryAt.IsZero() {
		next = s.retryAt
	} else {
		timers, err := s.d.Store.ArmedTimers(ctx)
		if err != nil {
			return nil, fmt.Errorf("sched: read the armed timers: %w", err)
		}
		for _, t := range timers {
			if _, ok := s.project(t.Project); !ok || !ownTimer(t.Kind) || s.errHeld(t.Project) {
				continue
			}
			if next.IsZero() || t.DueAt.Before(next) {
				next = t.DueAt
			}
		}
		for _, until := range s.errHold {
			if next.IsZero() || until.Before(next) {
				next = until
			}
		}
		if s.deployDrainUntil.IsZero() {
			at, err := s.nextAutoAnswer(ctx)
			if err != nil {
				return nil, err
			}
			if !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
	}
	if until, active := s.quotaUntil(); active {
		next = earliest(next, until)
	}
	if at := s.nextObserveWake(); !at.IsZero() && (next.IsZero() || at.Before(next)) {
		next = at
	}
	if s.deployDrainUntil.IsZero() {
		end, err := s.nextPauseEnd(ctx)
		if err != nil {
			return nil, err
		}
		next = earliest(next, end)
	}
	next = earliest(next, s.deployDrainUntil)
	next = earliest(next, s.stallWake)
	next = earliest(next, s.turnWake)
	next = earliest(next, s.nextQuotaWake())
	next = earliest(next, s.drainUntil)
	next = earliest(next, s.retentionAt)
	if next.IsZero() {
		return nil, nil
	}
	return s.d.Clock.At(next), nil
}
