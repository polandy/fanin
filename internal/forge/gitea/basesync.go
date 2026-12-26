package gitea

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/polandy/fanin/internal/forge"
)

// updateStyle merges the base into the branch, as GitHub's update-branch does.
const updateStyle = "merge"

type baseCompareJSON struct {
	TotalCommits *int `json:"total_commits"`
	Commits      []struct {
		Files []struct {
			Filename string `json:"filename"`
			Status   string `json:"status"`
		} `json:"files"`
	} `json:"commits"`
}

// BaseAhead compares head...base: the base commits head lacks and the paths they add (SCENARIOS MG-29, MG-30).
func (c *Client) BaseAhead(ctx context.Context, repo, base, head string) (forge.BaseDiff, error) {
	if base == "" || head == "" {
		return forge.BaseDiff{}, fmt.Errorf("%w: compare base %q head %q of %s; set both", forge.ErrInvalidRequest,
			base, head, repo)
	}
	rp, err := repoPath(repo)
	if err != nil {
		return forge.BaseDiff{}, err
	}
	var raw baseCompareJSON
	path := rp + "/compare/" + refPath(head) + "..." + refPath(base)
	if err := c.do(ctx, call{method: http.MethodGet, path: path, out: &raw}); err != nil {
		return forge.BaseDiff{}, fmt.Errorf("forge: cannot compare %s with %s of %s: %w", head, base, repo, err)
	}
	if raw.TotalCommits == nil {
		return forge.BaseDiff{}, fmt.Errorf("%w: compare %s...%s of %s: answer without total_commits",
			forge.ErrUnreadable, head, base, repo)
	}
	diff := forge.BaseDiff{Commits: *raw.TotalCommits}
	for _, cm := range raw.Commits {
		for _, f := range cm.Files {
			if f.Status == forge.StatusAdded {
				diff.Added = append(diff.Added, f.Filename)
			}
		}
	}
	return diff, nil
}

// UpdateBranch merges the base into the branch of PR number; Gitea names no merge commit.
func (c *Client) UpdateBranch(ctx context.Context, repo string, number int, head string) (string, error) {
	if head == "" {
		return "", fmt.Errorf("%w: update branch of %s PR %d without a head; pass the gated head", forge.ErrInvalidRequest,
			repo, number)
	}
	pp, err := prPath(repo, number)
	if err != nil {
		return "", err
	}
	q := url.Values{"style": {updateStyle}}
	if err := c.do(ctx, call{method: http.MethodPost, path: pp + "/update", query: q}); err != nil {
		return "", fmt.Errorf("forge: cannot update the branch of %s PR %d: %w", repo, number, err)
	}
	return "", nil
}
