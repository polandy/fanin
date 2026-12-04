package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/notify"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// startNtfy runs the background delivery of a queued notifier and, with it, the relay of owner events. A notifier
// that is not queued (the log, signal or webhook) starts nothing.
func startNtfy(ctx context.Context, n notify.Notifier, st *store.Store, log *slog.Logger, d deps) error {
	q, ok := n.(*notify.Queue)
	if !ok {
		return nil
	}
	r, err := notify.NewRelay(ctx, st, q, log, notify.WithClock(d.clock))
	if err != nil {
		return fmt.Errorf("fanind: start the owner event relay: %w", err)
	}
	safego.Go(ctx, log, q.Run)
	safego.Go(ctx, log, r.Run)
	return nil
}
