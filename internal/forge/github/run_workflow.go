package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

var _ forge.RunWorkflows = (*Client)(nil)

const (
	jqRunPath = ".path"
	jqNull    = "null"
)

// RunWorkflow reads the path of the workflow file run id ran, without the "@ref" GitHub may add (see SCENARIOS MG-8).
func (c *Client) RunWorkflow(ctx context.Context, repo string, id int64) (string, error) {
	out, err := c.gh(ctx, nil, cmdAPI, fmt.Sprintf("repos/%s/actions/runs/%d", repo, id), "--jq", jqRunPath)
	if err != nil {
		return "", err
	}
	file, _, _ := strings.Cut(strings.TrimSpace(string(out)), "@")
	if file == "" || file == jqNull {
		return "", fmt.Errorf("%w: run %d of %s names no workflow file", forge.ErrUnreadable, id, repo)
	}
	return file, nil
}
