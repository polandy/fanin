package github

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
)

type mergeBaseJSON struct {
	MergeBase struct {
		SHA string `json:"sha"`
	} `json:"merge_base_commit"`
}

// MergeBase compares head with the base branch of PR number and returns their merge base (SCENARIOS QL-6).
func (c *Client) MergeBase(ctx context.Context, repo string, number int, head string) (string, error) {
	pr, err := c.PR(ctx, repo, number)
	if err != nil {
		return "", err
	}
	if pr.HeadSHA != head {
		return "", fmt.Errorf("%w: %s#%d is at %s, not at %s", forge.ErrHeadMoved, repo, number, pr.HeadSHA, head)
	}
	out, err := c.gh(ctx, nil, "api", fmt.Sprintf("repos/%s/compare/%s...%s", repo, head, pr.BaseBranch))
	if err != nil {
		return "", err
	}
	var raw mergeBaseJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return "", fmt.Errorf("%w: compare %s...%s of %s: %w", forge.ErrUnreadable, head, pr.BaseBranch, repo, err)
	}
	if raw.MergeBase.SHA == "" {
		return "", fmt.Errorf("%w: compare %s...%s of %s: answer without merge_base_commit", forge.ErrUnreadable, head,
			pr.BaseBranch, repo)
	}
	return raw.MergeBase.SHA, nil
}
