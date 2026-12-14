package client

import (
	"context"
	"net/http"
	"net/url"

	"github.com/polandy/fanin/internal/api/wire"
)

// StatsBreakdown calls GET /api/v1/stats/breakdown: metric split by the dimension by over the range, for one project
// when project is set; empty values take the daemon's defaults (SCENARIOS SF-21, OA-52).
func (c *Client) StatsBreakdown(ctx context.Context, metric, by, rng, project string) (wire.StatsBreakdown, error) {
	v := url.Values{}
	for k, val := range map[string]string{"metric": metric, "by": by, "range": rng, queryProject: project} {
		if val != "" {
			v.Set(k, val)
		}
	}
	var b wire.StatsBreakdown
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/breakdown?"+v.Encode(), nil, &b)
	return b, err
}

// StatsSummary calls GET /api/v1/stats/summary: every metric over range (empty is the server default) and project.
func (c *Client) StatsSummary(ctx context.Context, rng, project string) (wire.StatsSummary, error) {
	var s wire.StatsSummary
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/summary"+statsQuery(url.Values{}, rng, project), nil, &s)
	return s, err
}

// StatsAfterWindows calls GET /api/v1/stats/after-windows: the overlap windows of the after-edges for one project when
// project is set; an empty since takes the daemon's default of 14d (SCENARIOS SF-42).
func (c *Client) StatsAfterWindows(ctx context.Context, project, since string) (wire.StatsAfterWindows, error) {
	v := url.Values{}
	if project != "" {
		v.Set(queryProject, project)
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

// StatsLearn calls GET /api/v1/stats/learn: the learn tasks, of one project when project is set (SCENARIOS LR-9).
func (c *Client) StatsLearn(ctx context.Context, project string) (wire.StatsLearn, error) {
	path := "/api/v1/stats/learn"
	if project != "" {
		path += "?" + url.Values{queryProject: {project}}.Encode()
	}
	var l wire.StatsLearn
	err := c.do(ctx, http.MethodGet, path, nil, &l)
	return l, err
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
		v.Set(queryProject, project)
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// Queue calls GET /api/v1/queue: each project's queued tasks in the scheduler's pick order with the reason each waits.
func (c *Client) Queue(ctx context.Context) (wire.QueueView, error) {
	var q wire.QueueView
	err := c.do(ctx, http.MethodGet, "/api/v1/queue", nil, &q)
	return q, err
}

// StatsCacheLoss calls GET /api/v1/stats/cache-loss: the runs that lost the prompt cache while waiting over the range,
// for one project when project is set (SCENARIOS SF-47).
func (c *Client) StatsCacheLoss(ctx context.Context, rng, project string) (wire.StatsCacheLoss, error) {
	var l wire.StatsCacheLoss
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/cache-loss"+statsQuery(url.Values{}, rng, project), nil, &l)
	return l, err
}
