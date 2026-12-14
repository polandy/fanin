package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
)

// StatsLessons calls GET /api/v1/stats/lessons: the lessons memory of every project, or of project when it is set
// (SCENARIOS RC-14).
func (c *Client) StatsLessons(ctx context.Context, project string) (wire.StatsLessons, error) {
	var l wire.StatsLessons
	path := "/api/v1/stats/lessons"
	if project != "" {
		path += "?" + url.Values{queryProject: {project}}.Encode()
	}
	err := c.do(ctx, http.MethodGet, path, nil, &l)
	return l, err
}

// DeleteLesson calls DELETE /api/v1/lessons/{project}/{id}: it removes one entry of a project's lessons memory
// (SCENARIOS RC-13).
func (c *Client) DeleteLesson(ctx context.Context, project string, id int64) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/lessons/"+url.PathEscape(project)+"/"+strconv.FormatInt(id, 10), nil, nil)
}
