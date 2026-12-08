package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/resultwatch"
	"github.com/polandy/fanin/internal/store"
)

// startResultWatch feeds each live run's result.json to reports (AW-42); the returned stop waits until it has ended.
func startResultWatch(ctx context.Context, storePath string, st *store.Store, reports *report.Service,
	log *slog.Logger, d deps) func() {
	ctx, cancel := context.WithCancel(ctx)
	feed := &resultwatch.Feeder{Store: st, Reports: reports, Clock: d.clock, Log: log,
		RunsDir: filepath.Join(filepath.Dir(storePath), RunsDir)}
	done := d.loops.Go(ctx, loopResultWatch, feed.Run)
	return func() {
		cancel()
		<-done
	}
}
