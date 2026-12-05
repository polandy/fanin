package main

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// startStats brings the metrics facts up to the event log, then keeps them there: one update per committed
// transition, no timer (SF-8). onUpdate, if not nil, runs after each update.
func startStats(ctx context.Context, st *store.Store, log *slog.Logger, onUpdate func()) error {
	update := func(c context.Context) error {
		res, err := st.UpdateStats(c)
		if err != nil {
			return fmt.Errorf("update the stats facts: %w", err)
		}
		if res.Tasks > 0 {
			log.DebugContext(c, "fanind: stats facts updated", "tasks", res.Tasks, "runs", res.Runs)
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
