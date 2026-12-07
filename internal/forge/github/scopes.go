package github

import (
	"context"
	"strings"

	"github.com/polandy/fanin/internal/forge"
)

// scopesHeader is the response header that lists a classic token's OAuth scopes.
const scopesHeader = "x-oauth-scopes"

// TokenScopes reads the token's OAuth scopes from the headers of GET /user (see SCENARIOS GH-54).
func (c *Client) TokenScopes(ctx context.Context) (forge.TokenScopeInfo, error) {
	out, err := c.gh(ctx, nil, "api", "-i", "user")
	if err != nil {
		return forge.TokenScopeInfo{}, err
	}
	return ParseScopes(string(out)), nil
}

// ParseScopes reads the X-OAuth-Scopes header out of the header block of an `gh api -i` answer.
func ParseScopes(out string) forge.TokenScopeInfo {
	head, _, _ := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n\n")
	for line := range strings.SplitSeq(head, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok || strings.ToLower(strings.TrimSpace(name)) != scopesHeader {
			continue
		}
		info := forge.TokenScopeInfo{Known: true}
		for s := range strings.SplitSeq(value, ",") {
			if s = strings.TrimSpace(s); s != "" {
				info.Scopes = append(info.Scopes, s)
			}
		}
		return info
	}
	return forge.TokenScopeInfo{}
}
