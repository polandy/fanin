package sched

import (
	"context"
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
