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
			&gen.GetStatsBreakdownParams{Metric: metric, By: by, Range: strPtr(rng), Project: strPtr(project)}, omitEmptyQuery)
	})
	return b, err
}

// StatsSummary calls GET /api/v1/stats/summary: every metric over range (empty is the server default) and project.
func (c *Client) StatsSummary(ctx context.Context, rng, project string) (wire.StatsSummary, error) {
	var s wire.StatsSummary
	err := call("GET /api/v1/stats/summary", &s, func() (*http.Response, error) {
		return c.gen.GetStatsSummary(ctx, &gen.GetStatsSummaryParams{Range: strPtr(rng), Project: strPtr(project)})
	})
	return s, err
}

// StatsAfterWindows calls GET /api/v1/stats/after-windows: the overlap windows of the after-edges for one project when
// project is set; an empty since takes the daemon's default of 14d (SCENARIOS SF-42).
func (c *Client) StatsAfterWindows(ctx context.Context, project, since string) (wire.StatsAfterWindows, error) {
	v := url.Values{}
	if project != "" {
		v.Set("project", project)
	}
	if since != "" {
		v.Set("since", since)
	}
	path := "/api/v1/stats/after-windows"
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var a wire.StatsAfterWindows
	err := c.do(ctx, http.MethodGet, path, nil, &a)
	return a, err
}

// StatsHealth calls GET /api/v1/stats/health: how far the stats reach and what they miss.
func (c *Client) StatsHealth(ctx context.Context) (wire.StatsHealth, error) {
	var h wire.StatsHealth
	err := call("GET /api/v1/stats/health", &h, func() (*http.Response, error) { return c.gen.GetStatsHealth(ctx, nil) })
	return h, err
}
