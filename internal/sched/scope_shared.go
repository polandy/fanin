package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// prFilesOutside reads the files of target with r and returns those outside f.Allowed, less the shared paths the PR
// tightens and the series files it renumbers to a number the task holds; a forge without patches leaves them
// outside (SCENARIOS SC-34, CH-95).
func prFilesOutside(ctx context.Context, r gate.Reader, target gate.Target, f scope.Facts) ([]string, error) {
	files, err := r.Files(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, err
	}
	out := scope.Outside(f.Allowed, files)
	pr, ok := r.(forge.Patches)
	if !ok || (!slices.ContainsFunc(out, func(p string) bool { return slices.Contains(f.Shared, p) }) &&
		!scope.InSeries(f.Series, out)) {
		return out, nil
	}
	patches, err := pr.Patches(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, fmt.Errorf("sched: read the diff of %s#%d for its shared paths and series files: %w", target.Repo,
			target.Number, err)
	}
	out, err = scope.DropRenumbered(f, scope.DropTightened(f.Shared, out, patches), patches)
	if err != nil {
		return nil, fmt.Errorf("sched: %s#%d: %w", target.Repo, target.Number, err)
	}
	return out, nil
}

// prScopeFacts are what prFilesOutside judges the PR of task by: its allowed paths, p's shared and guard paths and, where p
// reserves numbers, its series with the numbers task holds (SCENARIOS CH-95).
func (s *Scheduler) prScopeFacts(ctx context.Context, p config.Project, task model.Task) (scope.Facts, error) {
	f := scope.Facts{Allowed: task.AllowedPaths, Shared: p.ScopeSharedPaths}
	if p.Quality != nil {
		f.Guard = p.Quality.GuardPaths
	}
	if !p.ReserveNumbers {
		return f, nil
	}
	series, err := clash.ParseSeries(p.ClashSeries)
	if err != nil {
		return scope.Facts{}, fmt.Errorf("sched: project %s clash_series: %w", p.Name, err)
	}
	f.Series = series
	f.Reserved = func() (map[string][]int, error) { return s.d.Store.Reservations(ctx, task.ID) }
	return f, nil
}
