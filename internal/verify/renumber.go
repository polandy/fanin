package verify

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/scope"
)

// The git words of the renumber reads.
const (
	gitDiff     = "diff"
	gitNameOnly = "--name-only"
	gitHead     = "HEAD"
)

// renumberFacts adds to facts, where p reserves numbers and a series file is outside, the series, the numbers task
// holds and the files of the HEAD tree, and returns patches with git's renames and the other changed paths
// (SCENARIOS CH-106, CH-108).
func (s *Service) renumberFacts(ctx context.Context, r runtime.Runner, p config.Project, task model.Task, tree string,
	facts scope.Facts, out []string, patches []forge.FilePatch) (scope.Facts, []forge.FilePatch, error) {
	if !p.ReserveNumbers || s.d.Reservations == nil {
		return facts, patches, nil
	}
	series, err := clash.ParseSeries(p.ClashSeries)
	if err != nil {
		return scope.Facts{}, nil, fmt.Errorf("verify: project %q clash_series: %w", p.Name, err)
	}
	if !scope.InSeries(series, out) {
		return facts, patches, nil
	}
	base := remote + "/" + p.Base
	res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, gitDiff, "-M", "--name-status", "-z", base + "...HEAD"},
		Dir: tree, Timeout: scopeDiffTimeout})
	if err != nil {
		return scope.Facts{}, nil, fmt.Errorf("verify: project %q: list the changed paths with their status against "+
			"%s: %w; fetch the base branch and try again", p.Name, base, err)
	}
	facts.Series = series
	facts.Reserved = func() (map[string][]int, error) { return s.d.Reservations.Reservations(ctx, task.ID) }
	facts.AtHead = func(path string) (bool, error) {
		res, err := r.Run(ctx, runtime.Cmd{Argv: []string{gitProgram, "ls-tree", "-z", gitNameOnly, gitHead, "--", path},
			Dir: tree, Timeout: scopeDiffTimeout})
		if err != nil {
			return false, fmt.Errorf("verify: project %q: look up %s in the tree of %s: %w; commit the branch and "+
				"try again", p.Name, path, gitHead, err)
		}
		return strings.TrimSpace(string(res.Stdout)) != "", nil
	}
	return facts, scope.MarkChanges(patches, string(res.Stdout)), nil
}
