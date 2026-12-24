package gitea

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"

	"github.com/polandy/fanin/internal/forge"
)

// protectionJSON is one branch protection rule; RuleName is a branch name or a glob, BranchName its older field.
type protectionJSON struct {
	RuleName            string   `json:"rule_name"`
	BranchName          string   `json:"branch_name"`
	EnableStatusCheck   bool     `json:"enable_status_check"`
	StatusCheckContexts []string `json:"status_check_contexts"`
}

// RequiredContexts reads the status contexts the protection rule of branch requires: an exact rule wins over a glob,
// a rule without status checks requires none (SCENARIOS GT-15).
func (c *Client) RequiredContexts(ctx context.Context, repo, branch string) ([]string, error) {
	base, err := repoPath(repo)
	if err != nil {
		return nil, err
	}
	rules, err := pages[protectionJSON](ctx, c, base+"/branch_protections", nil)
	if err != nil {
		return nil, err
	}
	var hit *protectionJSON
	for i, r := range rules {
		name := r.RuleName
		if name == "" {
			name = r.BranchName
		}
		if name == branch {
			hit = &rules[i]
			break
		}
		if m, err := path.Match(name, branch); err == nil && m && hit == nil {
			hit = &rules[i]
		}
	}
	if hit == nil || !hit.EnableStatusCheck || len(hit.StatusCheckContexts) == 0 {
		return nil, nil
	}
	return hit.StatusCheckContexts, nil
}

var _ forge.RequiredContexts = (*Client)(nil)

// BranchProtected reads the protected flag of branch (SCENARIOS RH-24).
func (c *Client) BranchProtected(ctx context.Context, repo, branch string) (bool, error) {
	base, err := repoPath(repo)
	if err != nil {
		return false, err
	}
	var b struct {
		Protected *bool `json:"protected"`
	}
	err = c.do(ctx, call{method: http.MethodGet, path: base + "/branches/" + refPath(branch), out: &b})
	switch {
	case errors.Is(err, forge.ErrNotFound):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("protection of %s %s: %w", repo, branch, err)
	case b.Protected == nil:
		return false, fmt.Errorf("%w: protection of %s %s: no protected flag", forge.ErrUnreadable, repo, branch)
	}
	return *b.Protected, nil
}

var _ forge.BranchProtection = (*Client)(nil)
