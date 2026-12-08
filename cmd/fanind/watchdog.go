package main

import (
	"context"
	"log/slog"

	"github.com/polandy/fanin/internal/watchdog"
)

// newFeeder builds the service-manager watchdog feeder and the logger of its failed feeds (WD-12).
func newFeeder(log *slog.Logger, d deps) (*watchdog.Feeder, func(error), error) {
	send := d.notifySend
	if send == nil {
		send = watchdog.Datagram
	}
	f, err := watchdog.New(d.getenv, d.clock, send)
	warn := func(err error) { log.Warn("fanind: watchdog feed failed", "err", err) }
	return f, warn, err
}

// tickWatchdog feeds from a ticker for a daemon without a scheduler loop; the returned func stops it.
func tickWatchdog(ctx context.Context, f *watchdog.Feeder, warn func(error), lp *loops) func() {
	ctx, stop := context.WithCancel(ctx)
	done := lp.Go(ctx, loopWatchdog, func(c context.Context) { f.Run(c, warn) })
	return func() {
		stop()
		<-done
	}
}
