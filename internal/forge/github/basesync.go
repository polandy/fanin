package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

type compareJSON struct {
	AheadBy   *int `json:"ahead_by"`
	MergeBase *struct {
		SHA string `json:"sha"`
	} `json:"merge_base_commit"`
	Files []compareFile `json:"files"`
}

type compareFile struct {
	Filename string `json:"filename"`
	Status   string `json:"status"`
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

// updatePRJSON is what a branch update needs to know of a PR.
type updatePRJSON struct {
	Head struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type mergeCommitJSON struct {
	SHA     string `json:"sha"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
}

// UpdateBranch merges the base into the branch of PR number and returns the merge commit; a PR that is not at head, or
// a merge that landed on another commit or found the base already there, is ErrHeadMoved. A fork's branch is updated
// without naming the commit.
func (c *Client) UpdateBranch(ctx context.Context, repo string, number int, head string) (string, error) {
	if repo == "" || number <= 0 || head == "" {
		return "", fmt.Errorf("%w: update branch of repo %q PR %d head %q; set all three", forge.ErrInvalidRequest, repo,
			number, head)
	}
	pull := fmt.Sprintf("repos/%s/pulls/%d", repo, number)
	out, err := c.gh(ctx, nil, "api", pull)
	if err != nil {
		return "", err
	}
	var pr updatePRJSON
	if err := json.Unmarshal(out, &pr); err != nil {
		return "", fmt.Errorf("%w: %s: %w", forge.ErrUnreadable, pull, err)
	}
	if pr.Head.SHA == "" || pr.Head.Ref == "" || pr.Base.Ref == "" {
		return "", fmt.Errorf("%w: %s: answer without head or base", forge.ErrUnreadable, pull)
	}
	if pr.Head.SHA != head {
		return "", fmt.Errorf("%w: %s#%d is at %s, not at %s", forge.ErrHeadMoved, repo, number, pr.Head.SHA, head)
	}
	if !strings.EqualFold(pr.Head.Repo.FullName, repo) {
		_, err := c.ghWrite(ctx, nil, "api", "--method", "PUT", pull+"/update-branch", "-f", "expected_head_sha="+head)
		return "", err
	}
	out, err = c.ghWrite(ctx, nil, "api", "--method", "POST", fmt.Sprintf("repos/%s/merges", repo), "-f",
		"base="+pr.Head.Ref, "-f", "head="+pr.Base.Ref)
	if err != nil {
		return "", err
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return "", fmt.Errorf("%w: %s#%d got the base while it was updated at %s", forge.ErrHeadMoved, repo, number, head)
	}
	var merge mergeCommitJSON
	if err := json.Unmarshal(out, &merge); err != nil {
		return "", fmt.Errorf("%w: merge %s into %s of %s: %w", forge.ErrUnreadable, pr.Base.Ref, pr.Head.Ref, repo, err)
	}
	if merge.SHA == "" || len(merge.Parents) == 0 {
		return "", fmt.Errorf("%w: merge %s into %s of %s: answer without a commit and its parents", forge.ErrUnreadable,
			pr.Base.Ref, pr.Head.Ref, repo)
	}
	if merge.Parents[0].SHA != head {
		return "", fmt.Errorf("%w: %s#%d was at %s when the base was merged, not at %s", forge.ErrHeadMoved, repo, number,
			merge.Parents[0].SHA, head)
	}
	return merge.SHA, nil
}
