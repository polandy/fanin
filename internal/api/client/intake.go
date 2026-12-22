package client

import (
	"context"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/gen"
	"github.com/polandy/fanin/internal/api/wire"
)

// CheckTask calls POST /api/v1/tasks/check: the intake dry run of req, nothing queued (SCENARIOS IN-24).
func (c *Client) CheckTask(ctx context.Context, req wire.TaskRequest) (wire.TaskCheck, error) {
	var out wire.TaskCheck
	err := sendJSON("POST /api/v1/tasks/check", req, &out, func(ct string, b io.Reader) (*http.Response, error) {
		return c.gen.PostTasksCheckWithBody(ctx, ct, b)
	})
	return out, err
}

// ProjectPaths calls GET /api/v1/projects/{p}/paths: one directory of project's repo tree (SCENARIOS IN-25).
func (c *Client) ProjectPaths(ctx context.Context, project, prefix string) (wire.PathList, error) {
	var out wire.PathList
	err := call("GET /api/v1/projects/{p}/paths", &out, func() (*http.Response, error) {
		return c.gen.GetProjectsPPaths(ctx, project, &gen.GetProjectsPPathsParams{Prefix: strPtr(prefix)})
	})
	return out, err
}
