package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/polandy/fanin/internal/api/wire"
)

// VerifyProject calls GET /api/v1/projects/{p}/verify: the feature map and the coverage gaps of project.
func (c *Client) VerifyProject(ctx context.Context, project string) (wire.VerifyProject, error) {
	var v wire.VerifyProject
	err := c.do(ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(project)+"/verify", nil, &v)
	return v, err
}

// VerifyTask calls GET /api/v1/tasks/{id}/verify: the newest verify run of a task.
func (c *Client) VerifyTask(ctx context.Context, id string) (wire.VerifyTask, error) {
	var v wire.VerifyTask
	err := c.do(ctx, http.MethodGet, "/api/v1/tasks/"+url.PathEscape(id)+"/verify", nil, &v)
	return v, err
}

// VerifyHistory calls GET /api/v1/projects/{p}/verify/features/{name}/history for the newest limit runs.
func (c *Client) VerifyHistory(ctx context.Context, project, feature string, limit int) (wire.VerifyHistory, error) {
	var v wire.VerifyHistory
	path := "/api/v1/projects/" + url.PathEscape(project) + "/verify/features/" + url.PathEscape(feature) +
		"/history?limit=" + strconv.Itoa(limit)
	err := c.do(ctx, http.MethodGet, path, nil, &v)
	return v, err
}
