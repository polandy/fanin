package github

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// compareFilesMax is the most files the compare API lists for a comparison; a list this long may be cut.
const compareFilesMax = 300

// The jq filters of the paged pull request files read.
const (
	jqAllFiles   = ".[].filename"
	jqAddedFiles = `.[] | select(.status == "added") | .filename`
)

// Files lists every path the pull request changes since the merge base of its head and the current base branch.
func (c *Client) Files(ctx context.Context, repo string, number int) ([]string, error) {
	return c.filePaths(ctx, repo, number, "", jqAllFiles)
}

// AddedFiles lists the paths the pull request adds; an empty path is forge.ErrUnreadable.
func (c *Client) AddedFiles(ctx context.Context, repo string, number int) ([]string, error) {
	return c.filePaths(ctx, repo, number, forge.StatusAdded, jqAddedFiles)
}

// filePaths lists the changed paths of status (empty for all); jq selects the same from the paged fallback.
func (c *Client) filePaths(ctx context.Context, repo string, number int, status, jq string) ([]string, error) {
	changed, err := c.changedFiles(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	if len(changed) >= compareFilesMax {
		c.log.WarnContext(ctx, "forge: compare answer may be cut, reading the pull request's files", "repo", repo,
			"pr", number)
		return c.pullFiles(ctx, repo, number, jq)
	}
	paths := []string{}
	for _, f := range changed {
		if f.Filename == "" {
			return nil, fmt.Errorf("%w: files of %s#%d: empty path in the answer", forge.ErrUnreadable, repo, number)
		}
		if status == "" || f.Status == status {
			paths = append(paths, f.Filename)
		}
	}
	return paths, nil
}

// changedFiles compares base...head, so commits the base gained are never listed.
func (c *Client) changedFiles(ctx context.Context, repo string, number int) ([]compareFile, error) {
	pr, err := c.PR(ctx, repo, number)
	if err != nil {
		return nil, err
	}
	span, err := compareRange(pr)
	if err != nil {
		return nil, err
	}
	out, err := c.ghHead(ctx, repo, number, cmdAPI, fmt.Sprintf("repos/%s/compare/%s", repo, span))
	if err != nil {
		return nil, err
	}
	var raw compareJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, fmt.Errorf("%w: compare %s of %s: %w", forge.ErrUnreadable, span, repo, err)
	}
	if raw.MergeBase == nil || raw.MergeBase.SHA == "" || raw.Files == nil {
		return nil, fmt.Errorf("%w: compare %s of %s: answer without merge_base_commit or files", forge.ErrUnreadable,
			span, repo)
	}
	return raw.Files, nil
}

// compareRange is the base...head argument of the compare API; the head id keeps a kept answer to its head.
func compareRange(pr forge.PR) (string, error) {
	if pr.BaseBranch == "" || pr.HeadSHA == "" {
		return "", fmt.Errorf("%w: compare of %s#%d base %q head %q; set both", forge.ErrInvalidRequest, pr.Repo,
			pr.Number, pr.BaseBranch, pr.HeadSHA)
	}
	return pr.BaseBranch + "..." + pr.HeadSHA, nil
}

// pullFiles reads the paged files list of the pull request, which can be too long but never too short.
func (c *Client) pullFiles(ctx context.Context, repo string, number int, jq string) ([]string, error) {
	out, err := c.ghHead(ctx, repo, number, cmdAPI, "--paginate", fmt.Sprintf("repos/%s/pulls/%d/files", repo, number),
		"--jq", jq)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for line := range strings.Lines(string(out)) {
		path := strings.TrimRight(line, "\r\n")
		if path == "" {
			return nil, fmt.Errorf("%w: files of %s#%d: empty path in the answer", forge.ErrUnreadable, repo, number)
		}
		files = append(files, path)
	}
	return files, nil
}
