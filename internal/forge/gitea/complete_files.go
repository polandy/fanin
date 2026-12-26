package gitea

import (
	"context"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/forge"
)

// CompleteFiles lists every file the pull request changes with the old path of a renamed one; a list shorter than the
// PR's own count, or a PR without a count, is forge.ErrUnreadable (SCENARIOS QL-62).
func (c *Client) CompleteFiles(ctx context.Context, repo string, number int) ([]forge.FileChange, error) {
	base, err := prPath(repo, number)
	if err != nil {
		return nil, err
	}
	var pull struct {
		ChangedFiles *int `json:"changed_files"`
	}
	if err := c.do(ctx, call{method: http.MethodGet, path: base, out: &pull}); err != nil {
		return nil, err
	}
	if pull.ChangedFiles == nil {
		return nil, fmt.Errorf("%w: GET %s answered no changed_files", forge.ErrUnreadable, base)
	}
	listed, err := pages[forge.ListedFile](ctx, c, base+"/files", nil)
	if err != nil {
		return nil, err
	}
	changes, err := forge.ToFileChanges(listed, *pull.ChangedFiles)
	if err != nil {
		return nil, fmt.Errorf("GET %s/files: %w", base, err)
	}
	return changes, nil
}
