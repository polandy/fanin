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
	for k, val := range map[string]string{"metric": metric, "by": by, "range": rng, "project": project} {
		if val != "" {
			v.Set(k, val)
		}
	}
	var b wire.StatsBreakdown
	err := c.do(ctx, http.MethodGet, "/api/v1/stats/breakdown?"+v.Encode(), nil, &b)
	return b, err
}
