package main

import (
	"context"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// waitInputs reads the stats input of the tasks active in a window.
type waitInputs interface {
	CacheWaitInputs(ctx context.Context, from, to time.Time) ([]model.Input, error)
}

// cacheLossReader answers GET /api/v1/stats/cache-loss: it reads the store and applies the live config's cache TTL
// per worker kind and its price table (SCENARIOS SF-46, SF-47).
type cacheLossReader struct {
	in  waitInputs
	cfg config.Source
}

func newCacheLossReader(in waitInputs, cfg config.Source) cacheLossReader {
	return cacheLossReader{in: in, cfg: cfg}
}

// CacheLosses lists the runs with an idle wait that ended in (from, to].
func (r cacheLossReader) CacheLosses(ctx context.Context, from, to time.Time) ([]model.CacheLoss, error) {
	inputs, err := r.in.CacheWaitInputs(ctx, from, to)
	if err != nil {
		return nil, err
	}
	cfg := r.cfg.Current()
	prices := cfg.CostTable()
	var out []model.CacheLoss
	for _, in := range inputs {
		ttl := model.CacheTTLShort
		if len(in.Events) > 0 {
			if p, ok := cfg.Project(in.Events[0].Project); ok {
				ttl = cfg.WorkerKinds[p.WorkerKind].CacheTTLDuration()
			}
		}
		out = append(out, model.CacheLossesIn(in, ttl, prices, from, to)...)
	}
	return out, nil
}
