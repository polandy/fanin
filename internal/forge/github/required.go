package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

const ruleRequiredChecks = "required_status_checks"

type rulesJSON []struct {
	Type       string `json:"type"`
	Parameters struct {
		Checks []struct {
			Context string `json:"context"`
		} `json:"required_status_checks"`
	} `json:"parameters"`
}

type protectionJSON struct {
	Contexts []string `json:"contexts"`
	Checks   []struct {
		Context string `json:"context"`
	} `json:"checks"`
}

// RequiredChecks reads the checks the rulesets and the branch protection of branch require (see SCENARIOS GH-25).
func (c *Client) RequiredChecks(ctx context.Context, repo, branch string) ([]string, error) {
	if !strings.Contains(repo, "/") || branch == "" {
		return nil, fmt.Errorf("%w: required checks of repo %q branch %q; pass owner/name and a branch",
			forge.ErrInvalidRequest, repo, branch)
	}
	base := "repos/" + repo + "/"
	out, err := c.gh(ctx, nil, "api", base+"rules/branches/"+branch)
	if err != nil {
		return nil, fmt.Errorf("rulesets of %s %s: %w", repo, branch, err)
	}
	var rules rulesJSON
	if err := decodeStrict(out, &rules); err != nil {
		return nil, fmt.Errorf("%w: rulesets of %s %s: %w", forge.ErrUnreadable, repo, branch, err)
	}
	var names []string
	add := func(n string) {
		if n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	for _, r := range rules {
		if r.Type != ruleRequiredChecks {
			continue
		}
		for _, ch := range r.Parameters.Checks {
			add(ch.Context)
		}
	}
	out, err = c.gh(ctx, nil, "api", base+"branches/"+branch+"/protection/required_status_checks")
	if errors.Is(err, forge.ErrNotFound) {
		return names, nil
	}
	if err != nil {
		return nil, fmt.Errorf("branch protection of %s %s: %w", repo, branch, err)
	}
	var prot protectionJSON
	if err := decodeStrict(out, &prot); err != nil {
		return nil, fmt.Errorf("%w: branch protection of %s %s: %w", forge.ErrUnreadable, repo, branch, err)
	}
	for _, n := range prot.Contexts {
		add(n)
	}
	for _, ch := range prot.Checks {
		add(ch.Context)
	}
	return names, nil
}

// BranchProtected reads the protected flag of branch (RH-24).
func (c *Client) BranchProtected(ctx context.Context, repo, branch string) (bool, error) {
	if !strings.Contains(repo, "/") || branch == "" {
		return false, fmt.Errorf("%w: protection of repo %q branch %q; pass owner/name and a branch",
			forge.ErrInvalidRequest, repo, branch)
	}
	parts := strings.Split(branch, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	out, err := c.gh(ctx, nil, "api", "repos/"+repo+"/branches/"+strings.Join(parts, "/"))
	if errors.Is(err, forge.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("protection of %s %s: %w", repo, branch, err)
	}
	var b struct {
		Protected *bool `json:"protected"`
	}
	if err := json.Unmarshal(out, &b); err != nil {
		return false, fmt.Errorf("%w: protection of %s %s: %w", forge.ErrUnreadable, repo, branch, err)
	}
	if b.Protected == nil {
		return false, fmt.Errorf("%w: protection of %s %s: no protected flag", forge.ErrUnreadable, repo, branch)
	}
	return *b.Protected, nil
}

var _ forge.BranchProtection = (*Client)(nil)
