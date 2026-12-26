package sched

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/drain"
)

// RetryAfter is how long the loop waits before it retries a step that failed on a store read or write.
const RetryAfter = 30 * time.Second

// step reads new store events, fires due timers and fills free slots; it writes nothing when nothing changed.
func (s *Scheduler) step(ctx context.Context) {
	for p, until := range s.errHold {
		if !s.d.Clock.Now().Before(until) {
			delete(s.errHold, p)
		}
	}
	if s.d.Clock.Now().Before(s.retryAt) {
		return
	}
	s.retryAt = time.Time{}
	var err error
	s.timed(ctx, phaseDeployDrain, func() { err = s.syncDrain(ctx) })
	if err == nil {
		s.timed(ctx, phaseEvents, func() { err = s.readEvents(ctx) })
	}
	if err == nil {
		s.timed(ctx, phaseEvents, func() { err = s.hintScopes(ctx) })
	}
	// The drain is read before the timers: a budget timer must see it on the first step after a restart.
	if err == nil {
		s.timed(ctx, phaseDeployDrain, func() { err = s.syncDeployDrain(ctx) })
	}
	if err == nil {
		s.timed(ctx, phaseTimers, func() { err = s.fireTimers(ctx) })
	}
	if err == nil && s.deployDrainUntil.IsZero() {
		s.timed(ctx, phasePauses, func() { err = s.resumeExpired(ctx) })
	}
	s.timed(ctx, phaseObservers, func() { s.retryObservers(ctx) })
	if err == nil && s.d.Milestones != nil {
		s.timed(ctx, phaseMilestones, func() { err = s.d.Milestones.Advance(ctx) })
	}
	if err == nil && !s.d.Drain.On() && s.deployDrainUntil.IsZero() {
		s.timed(ctx, phaseDispatch, func() { err = s.dispatch(ctx) })
	}
	if err == nil {
		s.timed(ctx, phaseMergeTurns, func() { err = s.advanceTurns(ctx) })
	}
	if err == nil {
		s.timed(ctx, phaseStalls, func() { err = s.watchStalls(ctx) })
	}
	if err == nil {
		s.timed(ctx, phaseOwed, func() { err = s.payOwed(ctx) })
	}
	if err == nil && s.deployDrainUntil.IsZero() {
		s.timed(ctx, phaseAutoAnswer, func() { err = s.autoAnswerDue(ctx) })
	}
	if err == nil {
		s.timed(ctx, phaseReconcile, func() { err = s.reconcileAll(ctx) })
	}
	if err != nil {
		s.fail(ctx, err)
	}
	s.timed(ctx, phaseTelemetry, func() { s.pruneTelemetry(ctx) })
}

// SlowStep is how long one loop phase may take before it is logged as slow (SCENARIOS OB-24).
const SlowStep = 5 * time.Second

// slowStep is logged when one loop phase took SlowStep or longer.
const slowStep = "sched: slow loop step"

// The loop phases a slow step names.
const (
	phaseEvents      = "events"
	phaseTimers      = "timers"
	phasePauses      = "pauses"
	phaseDeployDrain = "deploy_drain"
	phaseObservers   = "observers"
	phaseMilestones  = "milestones"
	phaseDispatch    = "dispatch"
	phaseMergeTurns  = "merge_turns"
	phaseStalls      = "stalls"
	phaseOwed        = "owed"
	phaseAutoAnswer  = "auto_answer"
	phaseReconcile   = "reconcile"
	phaseTelemetry   = "telemetry"
	phasePosted      = "posted"
)

// timed runs one loop phase and warns when it took SlowStep or longer (SCENARIOS OB-24).
func (s *Scheduler) timed(ctx context.Context, phase string, fn func()) {
	start := s.d.Clock.Now()
	fn()
	if took := s.d.Clock.Now().Sub(start); took >= SlowStep {
		s.logFor("", "", "").WarnContext(ctx, slowStep, "phase", phase, "took", took)
	}
}

// fail logs a failed step and holds the loop for RetryAfter; a stop by ctx is not logged.
func (s *Scheduler) fail(ctx context.Context, err error) {
	s.failWith(ctx, s.d.Log, err)
}

func (s *Scheduler) failWith(ctx context.Context, log *slog.Logger, err error) {
	if ctx.Err() != nil {
		return
	}
	// The retry is due before the line is out: a reader of the line sees it armed.
	s.retryAt = s.reconcileBy(s.d.Clock.Now().Add(RetryAfter))
	if errors.Is(err, drain.ErrDraining) {
		return
	}
	log.ErrorContext(ctx, "sched: step failed, retrying", "err", err, "retry_in", RetryAfter)
}
