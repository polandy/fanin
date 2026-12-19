package github

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/polandy/fanin/internal/forge"
)

type compareJSON struct {
	AheadBy *int `json:"ahead_by"`
	Files   []struct {
		Filename string `json:"filename"`
		Status   string `json:"status"`
	} `json:"files"`
}

// BaseAhead compares head...base: the base commits head lacks and the paths they add (SCENARIOS MG-29, MG-30).
func (c *Client) BaseAhead(ctx context.Context, repo, base, head string) (forge.BaseDiff, error) {
	if repo == "" || base == "" || head == "" {
		return forge.BaseDiff{}, fmt.Errorf("%w: compare repo %q base %q head %q; set all three",
			forge.ErrInvalidRequest, repo, base, head)
	}
	out, err := c.gh(ctx, nil, "api", fmt.Sprintf("repos/%s/compare/%s...%s", repo, head, base))
	if err != nil {
		return forge.BaseDiff{}, err
	}
	var raw compareJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return forge.BaseDiff{}, fmt.Errorf("%w: compare %s...%s of %s: %w", forge.ErrUnreadable, head, base, repo, err)
	}
	if raw.AheadBy == nil {
		return forge.BaseDiff{}, fmt.Errorf("%w: compare %s...%s of %s: answer without ahead_by", forge.ErrUnreadable,
			head, base, repo)
	}
	diff := forge.BaseDiff{Commits: *raw.AheadBy}
	for _, f := range raw.Files {
		if f.Status == forge.StatusAdded {
			diff.Added = append(diff.Added, f.Filename)
		}
	}
	return diff, nil
}

// UpdateBranch merges the base into the branch of PR number; GitHub refuses it when the head is no longer head.
func (c *Client) UpdateBranch(ctx context.Context, repo string, number int, head string) error {
	if repo == "" || number <= 0 || head == "" {
		return fmt.Errorf("%w: update branch of repo %q PR %d head %q; set all three", forge.ErrInvalidRequest, repo,
			number, head)
	}
	_, err := c.ghWrite(ctx, nil, "api", "--method", "PUT", fmt.Sprintf("repos/%s/pulls/%d/update-branch", repo, number),
		"-f", "expected_head_sha="+head)
	return err
}
