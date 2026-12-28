package sched

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
)

// reviewRateLimited reports whether a failed review run of PR pr belongs to the account's rate hold: a rate limit
// starts or extends the hold, any other failure during an active hold is part of it. Either way a gate_retry is
// armed at the end of the hold (SCENARIOS GH-108).
func (s *GateControl) reviewRateLimited(ctx context.Context, p config.Project, run model.Run, pr int,
	cause error) (bool, error) {
	if deferred, err := s.host.deferForge(ctx, p, run, "#"+strconv.Itoa(pr), cause); err != nil || deferred {
		return deferred, err
	}
	if until, ok := forge.RateLimitUntil(cause); ok {
		if now := s.d.Clock.Now(); !until.After(now) {
			until = now.Add(forge.RateLimitDefaultWait)
		}
		if err := s.host.startRateHold(ctx, p, run, until); err != nil {
			return true, err
		}
	}
	return s.host.rateHeld(ctx, p, run, gate.TimerRetry)
}

// rateHoldEnd is when the account's hold lifts; zero without one.
func (s *Scheduler) rateHoldEnd(p config.Project) time.Time { return s.heads.forge[p.Forge].until }

// holdFresh starts the fresh review of head and holds the task from a worker while it runs; a review that could not
// start (a quota defers it, say) holds nothing, so the worker starts as before.
func (s *Scheduler) holdFresh(ctx context.Context, p config.Project, run model.Run, pr int,
	head string) (freshBegin, error) {
	if err := s.review(ctx, p, run, pr, head); err != nil {
		return freshBegin{}, err
	}
	if !s.inFlight(run.TaskID, model.LeaseReview) && s.deciding[run.TaskID].head == "" {
		delete(s.fresh.hold, run.TaskID)
		if held, err := s.rateHeld(ctx, p, run, gate.TimerRetry); err != nil || held {
			if held {
				s.fresh.hold[run.TaskID], s.fresh.until[run.TaskID] = true, s.rateHoldEnd(p)
			}
			return freshBegin{held: held}, err
		}
		return freshBegin{}, nil
	}
	delete(s.fresh.until, run.TaskID)
	delete(s.fresh.again, run.TaskID)
	s.fresh.hold[run.TaskID] = true
	return freshBegin{held: true}, nil
}

// holdAbsorbed keeps a queued task whose fresh review failed in the forge hold from a worker until the hold ends and
// the review has run again.
func (s *GateControl) holdAbsorbed(ctx context.Context, p config.Project, id model.TaskID) error {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return fmt.Errorf("sched: read task %s: %w", id, err)
	}
	if task.State == model.TaskQueued {
		s.fresh.hold[id], s.fresh.until[id], s.fresh.again[id] = true, s.host.rateHoldEnd(p), true
	}
	return nil
}
