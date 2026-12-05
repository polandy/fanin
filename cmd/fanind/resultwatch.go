package main

import (
	"context"
	"log/slog"
	"path/filepath"

	"github.com/polandy/fanin/internal/report"
	"github.com/polandy/fanin/internal/resultwatch"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// startResultWatch feeds each live run's result.json to reports (AW-40); the returned stop waits until it has ended.
func startResultWatch(ctx context.Context, storePath string, st *store.Store, reports *report.Service,
	log *slog.Logger, d deps) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	feed := &resultwatch.Feeder{Store: st, Reports: reports, Clock: d.clock, Log: log,
		RunsDir: filepath.Join(filepath.Dir(storePath), RunsDir)}
	safego.Go(ctx, log, func(c context.Context) {
		defer close(done)
		feed.Run(c)
	})
	return func() {
		cancel()
		<-done
	}
}
