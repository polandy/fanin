package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

const (
	jqChangedCount  = ".changed_files"
	jqCompleteFiles = ".[] | {filename, status, previous_filename} | @json"
)

// CompleteFiles lists every file the pull request changes with the old path of a renamed one. GitHub cuts the list at
// 3000 files, so one shorter than the PR's own count is forge.ErrUnreadable (SCENARIOS QL-62).
func (c *Client) CompleteFiles(ctx context.Context, repo string, number int) ([]forge.FileChange, error) {
	pull := fmt.Sprintf("repos/%s/pulls/%d", repo, number)
	out, err := c.ghHead(ctx, repo, number, cmdAPI, pull, "--jq", jqChangedCount)
	if err != nil {
		return nil, err
	}
	count, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, fmt.Errorf("%w: changed file count of %s#%d: %w", forge.ErrUnreadable, repo, number, err)
	}
	out, err = c.ghHead(ctx, repo, number, cmdAPI, "--paginate", pull+"/files", "--jq", jqCompleteFiles)
	if err != nil {
		return nil, err
	}
	var listed []forge.ListedFile
	for line := range strings.Lines(string(out)) {
		var f forge.ListedFile
		if err := decodeStrict([]byte(line), &f); err != nil {
			return nil, fmt.Errorf("%w: files of %s#%d: %w", forge.ErrUnreadable, repo, number, err)
		}
		listed = append(listed, f)
	}
	changes, err := forge.ToFileChanges(listed, count)
	if err != nil {
		return nil, fmt.Errorf("files of %s#%d: %w", repo, number, err)
	}
	return changes, nil
}
