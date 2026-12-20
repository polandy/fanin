package api

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// CacheLossReader reads, per run, the idle waits in (from, to] that outlived the run's prompt cache TTL.
type CacheLossReader interface {
	CacheLosses(ctx context.Context, from, to time.Time) ([]model.CacheLoss, error)
}

// ErrNoCacheLoss is the answer of GET /api/v1/stats/cache-loss when fanind runs without a reader.
var ErrNoCacheLoss = errors.New("fanind runs without the cache loss reader; build api.Config with CacheLoss")

func statsCacheLoss(ctx context.Context, q statsQuery) (any, error) {
	if q.loss == nil {
		return nil, ErrNoCacheLoss
	}
	rows, err := q.loss.CacheLosses(ctx, q.window.From, q.window.To)
	if err != nil {
		return nil, err
	}
	if len(q.projects) > 0 {
		var keep []model.CacheLoss
		for _, r := range rows {
			if slices.Contains(q.projects, r.Project) {
				keep = append(keep, r)
			}
		}
		rows = keep
	}
	sum := model.SumCacheLosses(rows)
	out := wire.StatsCacheLoss{Range: string(q.rng), From: q.window.From, To: q.window.To, Project: q.project,
		RunsWithWaits: sum.RunsWithWaits, RunsLost: sum.RunsLost, Waits: sum.Waits, Lost: sum.Lost,
		WaitSeconds: sum.WaitSeconds, ByKind: map[string]int{}, USDEq: sum.USD, Unpriced: sum.Unpriced}
	for k, n := range sum.ByKind {
		out.ByKind[string(k)] = n
	}
	return out, nil
}
