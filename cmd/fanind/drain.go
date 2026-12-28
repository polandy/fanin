package main

import (
	"cmp"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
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
