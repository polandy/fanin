package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

const (
	// statsMinInterval is the least time between two stats updates; commits within it share one (SCENARIOS SF-36).
	statsMinInterval = 10 * time.Second
	// statsSlowWrite is the write-connection time of an update above which fanind warns (SCENARIOS SF-35).
	statsSlowWrite = time.Second
)

// startStats brings the metrics facts up to the event log, then keeps them there: after committed transitions, at
// most one update per statsMinInterval, no timer while nothing commits (SF-8, SF-36). onUpdate, if not nil, runs
// after each update.
func startStats(ctx context.Context, st *store.Store, clk clock.Clock, log *slog.Logger, onUpdate func()) error {
	var last time.Time
	update := func(c context.Context) error {
		last = clk.Now()
		res, err := st.UpdateStats(c)
		if err != nil {
			return fmt.Errorf("update the stats facts: %w", err)
		}
		attrs := []any{"tasks", res.Tasks, "runs", res.Runs, "derive", res.Derive, "conn_wait", res.Wait, "write", res.Write}
		if res.Wait+res.Write > statsSlowWrite {
			log.WarnContext(c, "fanind: stats update held the store connection long", attrs...)
		} else if res.Tasks > 0 {
			log.DebugContext(c, "fanind: stats facts updated", attrs...)
		}
		if onUpdate != nil {
			onUpdate()
		}
		return nil
	}
	changed := st.Changed()
	if err := update(ctx); err != nil {
		return err
	}
	safego.Go(ctx, log, func(c context.Context) {
		for {
			select {
			case <-c.Done():
				return
			case <-changed:
			}
			select {
			case <-c.Done():
				return
			case <-clk.At(last.Add(statsMinInterval)):
			}
			changed = st.Changed()
			if err := update(c); err != nil && c.Err() == nil {
				log.ErrorContext(c, "fanind: stats update failed; the next commit retries", "err", err)
			}
		}
	})
	return nil
}

// statsRebuilder serves POST /api/v1/stats/rebuild.
type statsRebuilder struct{ st *store.Store }

// RebuildStats re-derives every fact and says how many rows it wrote.
func (r statsRebuilder) RebuildStats(ctx context.Context) (string, error) {
	res, err := r.st.RebuildStats(ctx)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("rebuilt %d tasks, %d runs", res.Tasks, res.Runs), nil
}

// recordRelease sets the release marker of this build unless the newest one already names it (SCENARIOS SF-40).
func recordRelease(ctx context.Context, st *store.Store, ver, commit string, log *slog.Logger) error {
	added, err := st.EnsureReleaseMarker(ctx, ver+" "+commit, "fanind "+ver+" ("+commit+")")
	if err != nil {
		return fmt.Errorf("record the release marker: %w", err)
	}
	if added {
		log.InfoContext(ctx, "fanind: release marker set", "version", ver, "commit", commit)
	}
	return nil
}
