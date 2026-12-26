package client

import (
	"context"
	"net/http"

	"github.com/polandy/fanin/internal/api/gen"
	"github.com/polandy/fanin/internal/api/wire"
)

// StatsBreakdown calls GET /api/v1/stats/breakdown: metric split by the dimension by over the range, for one project
// when project is set; empty values take the daemon's defaults (SCENARIOS SF-21, OA-52).
func (c *Client) StatsBreakdown(ctx context.Context, metric, by, rng, project string) (wire.StatsBreakdown, error) {
	var b wire.StatsBreakdown
	err := call("GET /api/v1/stats/breakdown", &b, func() (*http.Response, error) {
		return c.gen.GetStatsBreakdown(ctx,
			&gen.GetStatsBreakdownParams{Metric: metric, By: by, Range: strPtr(rng), Project: projectSet(project)}, omitEmptyQuery)
	})
	return b, err
}

// StatsSummary calls GET /api/v1/stats/summary: every metric over range (empty is the server default) and project.
func (c *Client) StatsSummary(ctx context.Context, rng, project string) (wire.StatsSummary, error) {
	var s wire.StatsSummary
	err := call("GET /api/v1/stats/summary", &s, func() (*http.Response, error) {
		return c.gen.GetStatsSummary(ctx, &gen.GetStatsSummaryParams{Range: strPtr(rng), Project: projectSet(project)})
	})
	return s, err
}

// StatsAfterWindows calls GET /api/v1/stats/after-windows: the overlap windows of the after-edges for one project when
// project is set; an empty since takes the daemon's default of 14d (SCENARIOS SF-42).
func (c *Client) StatsAfterWindows(ctx context.Context, project, since string) (wire.StatsAfterWindows, error) {
	var a wire.StatsAfterWindows
	err := call("GET /api/v1/stats/after-windows", &a, func() (*http.Response, error) {
		return c.gen.GetStatsAfterWindows(ctx, &gen.GetStatsAfterWindowsParams{Project: strPtr(project), Since: strPtr(since)})
	})
	return a, err
}

// StatsLearn calls GET /api/v1/stats/learn: the learn tasks, of one project when project is set (SCENARIOS LR-9).
func (c *Client) StatsLearn(ctx context.Context, project string) (wire.StatsLearn, error) {
	var l wire.StatsLearn
	err := call("GET /api/v1/stats/learn", &l, func() (*http.Response, error) {
		return c.gen.GetStatsLearn(ctx, &gen.GetStatsLearnParams{Project: strPtr(project)})
	})
	return l, err
}

// StatsCauses calls GET /api/v1/stats/causes: the recurring costs over range (empty is the server default), of one
// project when project is set (SCENARIOS SF-91).
func (c *Client) StatsCauses(ctx context.Context, rng, project string) (wire.StatsCauses, error) {
	var out wire.StatsCauses
	err := call("GET /api/v1/stats/causes", &out, func() (*http.Response, error) {
		return c.gen.GetStatsCauses(ctx, &gen.GetStatsCausesParams{Range: strPtr(rng), Project: strPtr(project)})
	})
	return out, err
}

// StatsHealth calls GET /api/v1/stats/health: how far the stats reach and what they miss.
func (c *Client) StatsHealth(ctx context.Context) (wire.StatsHealth, error) {
	var h wire.StatsHealth
	err := call("GET /api/v1/stats/health", &h, func() (*http.Response, error) { return c.gen.GetStatsHealth(ctx, nil) })
	return h, err
}

// Queue calls GET /api/v1/queue: each project's queued tasks in the scheduler's pick order with the reason each waits.
func (c *Client) Queue(ctx context.Context) (wire.QueueView, error) {
	var q wire.QueueView
	err := call("GET /api/v1/queue", &q, func() (*http.Response, error) { return c.gen.GetQueue(ctx) })
	return q, err
}

// StatsCacheLoss calls GET /api/v1/stats/cache-loss: the runs that lost the prompt cache while waiting over the range,
// for one project when project is set (SCENARIOS SF-47).
func (c *Client) StatsCacheLoss(ctx context.Context, rng, project string) (wire.StatsCacheLoss, error) {
	var l wire.StatsCacheLoss
	err := call("GET /api/v1/stats/cache-loss", &l, func() (*http.Response, error) {
		return c.gen.GetStatsCacheLoss(ctx, &gen.GetStatsCacheLossParams{Range: strPtr(rng), Project: projectSet(project)})
	})
	return l, err
}

// StatsTokenCost calls GET /api/v1/stats/token-cost: the token use per merged PR over the range, for one project when
// project is set (SCENARIOS SF-48 to SF-50).
func (c *Client) StatsTokenCost(ctx context.Context, rng, project string) (wire.StatsTokenCost, error) {
	var t wire.StatsTokenCost
	err := call("GET /api/v1/stats/token-cost", &t, func() (*http.Response, error) {
		return c.gen.GetStatsTokenCost(ctx, &gen.GetStatsTokenCostParams{Range: strPtr(rng), Project: projectSet(project)})
	})
	return t, err
}

// StatsCost calls GET /api/v1/stats/cost: the paid subscription against the API list-price equivalent over the
// range, for one project when project is set (SCENARIOS SF-56).
func (c *Client) StatsCost(ctx context.Context, rng, project string) (wire.StatsCost, error) {
	var out wire.StatsCost
	err := call("GET /api/v1/stats/cost", &out, func() (*http.Response, error) {
		return c.gen.GetStatsCost(ctx, &gen.GetStatsCostParams{Range: strPtr(rng), Project: projectSet(project)})
	})
	return out, err
}

// projectSet is the project parameter of one project; nil for all.
func projectSet(project string) *[]string {
	if project == "" {
		return nil
	}
	return &[]string{project}
}
