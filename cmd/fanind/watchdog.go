package main

import (
	"context"
	"log/slog"

	"github.com/polandy/fanin/internal/safego"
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
func tickWatchdog(ctx context.Context, f *watchdog.Feeder, warn func(error), log *slog.Logger) func() {
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	safego.Go(ctx, log, func(c context.Context) {
		defer close(done)
		f.Run(c, warn)
	})
	return func() {
		stop()
		<-done
	}
}
