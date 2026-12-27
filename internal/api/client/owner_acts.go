package client

import (
	"context"
	"net/url"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
)

// OwnerActs calls GET /api/v1/owner/acts; a zero limit is the server's default, a zero before starts at the newest.
func (c *Client) OwnerActs(ctx context.Context, limit int, before int64) (wire.OwnerActs, error) {
	v := url.Values{}
	pageQuery(v, limit, "")
	if before != 0 {
		v.Set("before", strconv.FormatInt(before, 10))
	}
	var out wire.OwnerActs
	err := c.getQuery(ctx, "/api/v1/owner/acts", v, &out)
	return out, err
}
