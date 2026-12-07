package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/polandy/fanin/internal/api/wire"
)

// StatsSummary calls GET /api/v1/stats/summary: every metric over range (empty is the server default) and project.
func (c *Client) StatsSummary(ctx context.Context, rng, project string) (wire.StatsSummary, error) {
	var s wire.StatsSummary
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/summary"+statsQuery(url.Values{}, rng, project), nil, &s)
	return s, err
}

// StatsBreakdown calls GET /api/v1/stats/breakdown: metric split by the dimension by over range and project.
func (c *Client) StatsBreakdown(ctx context.Context, metric, by, rng, project string) (wire.StatsBreakdown, error) {
	var b wire.StatsBreakdown
	v := url.Values{"metric": {metric}, "by": {by}}
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/breakdown"+statsQuery(v, rng, project), nil, &b)
	return b, err
}

// StatsHealth calls GET /api/v1/stats/health: how far the stats reach and what they miss.
func (c *Client) StatsHealth(ctx context.Context) (wire.StatsHealth, error) {
	var h wire.StatsHealth
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/health", nil, &h)
	return h, err
}

func statsQuery(v url.Values, rng, project string) string {
	if rng != "" {
		v.Set("range", rng)
	}
	if project != "" {
		v.Set("project", project)
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}
