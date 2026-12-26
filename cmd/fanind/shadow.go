package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/shadow"
	"github.com/polandy/fanin/internal/store"
)

// startShadow imports dir once, then keeps importing it until the returned stop, which waits for the loop; the
// projects with loop: fanin are skipped.
func startShadow(ctx context.Context, dir string, cfg config.Config, st *store.Store, log *slog.Logger,
	d deps) (func(), error) {
	im := shadow.New(dir, st, d.clock, log)
	im.Skip = fanin(cfg)
	if d.probe != nil {
		im.Probe = d.probe
	}
	if err := im.Import(ctx); err != nil {
		return nil, fmt.Errorf("fanind: first shadow import: %w; fix the state directory or drop --shadow", err)
	}
	loopCtx, cancel := context.WithCancel(ctx)
	done := d.loops.Go(loopCtx, loopShadow, im.Run)
	log.InfoContext(ctx, "fanind: shadow import running", "dir", dir, "interval", shadow.Interval)
	return func() {
		cancel()
		<-done
	}, nil
}
