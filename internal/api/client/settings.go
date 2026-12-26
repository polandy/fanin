package client

import (
	"context"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
)

// Settings calls GET /api/v1/settings.
func (c *Client) Settings(ctx context.Context) (wire.Settings, error) {
	var out wire.Settings
	err := call("GET /api/v1/settings", &out, func() (*http.Response, error) { return c.gen.GetSettings(ctx) })
	return out, err
}

// SetAutonomy calls PUT .../autonomy for project, or for the global scope when project is empty.
func (c *Client) SetAutonomy(ctx context.Context, project string, req wire.AutonomyRequest) (wire.Ack, error) {
	if project == "" {
		return ack("PUT /api/v1/settings/autonomy", req, func(ct string, body io.Reader) (*http.Response, error) {
			return c.gen.PutSettingsAutonomyWithBody(ctx, ct, body)
		})
	}
	return ack("PUT /api/v1/projects/{p}/autonomy", req, func(ct string, body io.Reader) (*http.Response, error) {
		return c.gen.PutProjectsPAutonomyWithBody(ctx, project, ct, body)
	})
}

// ClearProjectAutonomy calls DELETE /api/v1/projects/{p}/autonomy: the project follows the global value again.
func (c *Client) ClearProjectAutonomy(ctx context.Context, project string) (wire.Ack, error) {
	return bare("DELETE /api/v1/projects/{p}/autonomy", func() (*http.Response, error) {
		return c.gen.DeleteProjectsPAutonomy(ctx, project)
	})
}
