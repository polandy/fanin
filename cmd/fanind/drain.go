package main

import (
	"cmp"
	"context"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/drain"
)

// drainDaemon drains fanind once it is told to stop: the scheduler takes no new lease and ends once its activities
// have, then the verify runs in flight finish; drain_timeout bounds the whole wait (SCENARIOS RP-17, RP-18).
func drainDaemon(live *config.Live, loopDone <-chan struct{}, log *slog.Logger, d deps) {
	timeout := cmp.Or(live.Current().DrainTimeout.Std(), config.DefaultDrainTimeout)
	log.Info("fanind: draining before the stop", "drain_timeout", timeout)
	d.drain.Stop()
	deadline := d.clock.After(timeout)
	if loopDone != nil {
		select {
		case <-loopDone:
		case <-deadline:
			log.Warn("fanind: drain_timeout passed before the scheduler ended; stopping it")
			return
		}
	}
	select {
	case <-d.drain.VerifyIdle():
		log.Info("fanind: drained")
	case <-deadline:
		log.Warn("fanind: drain_timeout passed with verify runs in flight; cutting them", "runs", d.drain.Verifying())
	}
}

// newDrainState is fanind's drain switch; each verify hold is bounded by self_deploy.verify_hold_max as live config
// has it when the hold begins (SCENARIOS RP-59).
func newDrainState(live *config.Live, log *slog.Logger, clk clock.Clock) *drain.State {
	return drain.New().WithLog(log).WithHoldLimit(clk, func() time.Duration { return live.Current().VerifyHoldMax() })
}

// startVerifyHold runs the loop that cuts each verify hold at its limit; the returned channel closes when it ended.
func startVerifyHold(ctx context.Context, d deps) <-chan struct{} {
	return d.loops.Go(ctx, loopVerifyHold, d.drain.WatchHold)
}
