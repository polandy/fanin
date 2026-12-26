package hygiene

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
)

// ErrCommits is the commit messages of a PR the forge would not give.
var ErrCommits = errors.New("hygiene: read commits failed")

// Commits reads the commit messages of a PR, oldest first.
type Commits interface {
	Commits(ctx context.Context, repo string, number int) ([]string, error)
}

// Describe is the PR rules of p as the worker prompt names them; empty when p has none.
func Describe(p config.Project) string {
	var lines []string
	if p.PRTitlePattern != "" {
		lines = append(lines, "- The PR title must match the regular expression `"+p.PRTitlePattern+"`.")
	}
	if len(p.CommitTrailers) > 0 {
		lines = append(lines, "- The PR's commits must carry these trailers (`Key: value` lines in the last paragraph of a "+
			"commit message): "+trailerList(p.CommitTrailers)+".")
	}
	if len(lines) > 0 {
		lines = append(lines, "fanind checks both before the CI gate and nudges you with the exact correction.")
	}
	return strings.Join(lines, "\n")
}

func trailerList(keys []string) string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = "`" + k + ":`"
	}
	return strings.Join(out, ", ")
}

// Check lists what title and commit messages break of p's pr_title_pattern and commit_trailers, each with the
// exact correction. A key counts as carried when any commit has it as a trailer, as the squash merge collects them.
func Check(p config.Project, title string, commits []string) []string {
	var out []string
	if p.PRTitlePattern != "" {
		if re, err := regexp.Compile(p.PRTitlePattern); err == nil && !re.MatchString(title) {
			out = append(out, fmt.Sprintf("The PR title %q does not match `%s` (pr_title_pattern); change the PR title "+
				"so it does.", title, p.PRTitlePattern))
		}
	}
	have := map[string]bool{}
	for _, t := range forge.CommitTrailers(commits) {
		have[strings.ToLower(t.Key)] = true
	}
	for _, k := range p.CommitTrailers {
		if !have[strings.ToLower(k)] {
			out = append(out, fmt.Sprintf("No commit of the PR carries a `%s:` trailer (commit_trailers); add it as the last "+
				"paragraph of a commit message, e.g. `%s: <value>`, and push.", k, k))
		}
	}
	return out
}

// violations reads the commits when trailers are required and checks the PR against the project's rules.
func (t Tidy) violations(ctx context.Context, req Request, title string) ([]string, error) {
	p := req.Project
	var commits []string
	if len(p.CommitTrailers) > 0 {
		if t.Commits == nil {
			return nil, fmt.Errorf("%w: project %s sets commit_trailers but the forge cannot read commits; use the github "+
				"or gitea forge", ErrCommits, p.Name)
		}
		var err error
		if commits, err = t.Commits.Commits(ctx, req.Repo, req.Head.Number); err != nil {
			return nil, fmt.Errorf("%w: %s#%d: %w; retry or check the forge token", ErrCommits, req.Repo, req.Head.Number, err)
		}
	}
	left, err := t.leftovers(ctx, req)
	return append(Check(p, title, commits), left...), err
}
