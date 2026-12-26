package gitea

import (
	"context"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/forge"
)

type mergeBaseJSON struct {
	Head      refJSON `json:"head"`
	MergeBase string  `json:"merge_base"`
}

// MergeBase returns the merge base Gitea keeps on PR number (SCENARIOS QL-6).
func (c *Client) MergeBase(ctx context.Context, repo string, number int, head string) (string, error) {
	path, err := prPath(repo, number)
	if err != nil {
		return "", err
	}
	var raw mergeBaseJSON
	if err := c.do(ctx, call{method: http.MethodGet, path: path, out: &raw}); err != nil {
		return "", err
	}
	if raw.Head.SHA != head {
		return "", fmt.Errorf("%w: %s#%d is at %q, not at %s", forge.ErrHeadMoved, repo, number, raw.Head.SHA, head)
	}
	if raw.MergeBase == "" {
		return "", fmt.Errorf("%w: GET %s: answer without merge_base", forge.ErrUnreadable, path)
	}
	return raw.MergeBase, nil
}
