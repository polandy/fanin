package doctor

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/forge/github"
)

// CheckTokenScope checks that a GitHub token can merge a PR that changes workflow files (GH-54).
const CheckTokenScope = "token-scope"

// tokenScope fails a local GitHub project whose repo has .github/workflows when the token lacks the workflow scope:
// GitHub refuses to merge a PR that changes a workflow file without it. A token that reports no scopes is skipped.
func (d *doctor) tokenScope(ctx context.Context, p config.Project) {
	if p.Host != config.HostLocal || d.cfg.Forges[p.Forge].Kind != config.ForgeGitHub {
		return
	}
	files, err := filepath.Glob(filepath.Join(p.Path, filepath.FromSlash(forge.WorkflowDir), "*.y*ml"))
	if err != nil {
		d.add(CheckTokenScope, p.Name, fmt.Errorf("list %s: %w", forge.WorkflowDir, err))
		return
	}
	if len(files) == 0 {
		return
	}
	out, err := d.gh(ctx, d.cfg.Forges[p.Forge], "api", "-i", "user")
	if err != nil {
		d.add(CheckTokenScope, p.Name, fmt.Errorf("read the scopes of the %s token: %w", p.Forge, err))
		return
	}
	info := github.ParseScopes(string(out))
	switch {
	case !info.Known:
		d.skip(CheckTokenScope, p.Name, "the token reports no scopes (fine-grained token); cannot check "+forge.ScopeWorkflow)
	case info.Lacks(forge.ScopeWorkflow):
		d.add(CheckTokenScope, p.Name, fmt.Errorf("the %s token has scopes %s but not %q, which a PR that changes "+
			"%s needs to merge; refresh it with: gh auth refresh -s %s", p.Forge, strings.Join(info.Scopes, ", "),
			forge.ScopeWorkflow, forge.WorkflowDir, forge.ScopeWorkflow))
	default:
		d.add(CheckTokenScope, p.Name, nil, "token has the "+forge.ScopeWorkflow+" scope")
	}
}
