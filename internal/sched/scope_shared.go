package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/scope"
)

// prFilesOutside reads the files of target with r and returns those outside allowed_paths of task that hold its PR: less
// the shared paths the PR tightens, and only the held ones where the list is a hint, a moved file by both names. A forge
// without patches leaves the shared paths outside (SCENARIOS SC-34, SC-65).
func prFilesOutside(ctx context.Context, r gate.Reader, target gate.Target, p config.Project, task model.Task) ([]string,
	error) {
	files, err := r.Files(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, err
	}
	hint, shared := p.ScopeAdvises(task), p.ScopeSharedPaths
	out := scope.Outside(task.AllowedPaths, files)
	pr, ok := r.(forge.Patches)
	if ok && (hint || slices.ContainsFunc(out, func(f string) bool { return slices.Contains(shared, f) })) {
		patches, err := pr.Patches(ctx, target.Repo, target.Number)
		if err != nil {
			return nil, fmt.Errorf("sched: read the diff of %s#%d for its files outside the scope: %w", target.Repo,
				target.Number, err)
		}
		if hint {
			out = scope.Outside(task.AllowedPaths, scope.WithMoved(files, patches))
		}
		out = scope.DropTightened(shared, out, patches)
	}
	if hint {
		return scope.Held(shared, out), nil
	}
	return out, nil
}

// widenFits reports whether allowed_paths of the task plus files stay within the cap after compaction.
func (s *Scheduler) widenFits(ctx context.Context, p config.Project, id model.TaskID, files []string) (bool, error) {
	task, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return false, fmt.Errorf("sched: read task %s to check its scope: %w", id, err)
	}
	var guard []string
	if p.Quality != nil {
		guard = p.Quality.GuardPaths
	}
	_, err = scope.Merge(task.AllowedPaths, files, guard)
	return err == nil, nil
}

// withoutRenumbered returns outside less the files the verdict of fanin/scope took as renumbered: the widening
// reader judges them exactly as the gate did (SCENARIOS CH-106, CH-108).
func withoutRenumbered(outside []string, v scope.Verdict) []string {
	renumbered := scope.RenumberedPaths(v.Implied)
	return slices.DeleteFunc(outside, func(o string) bool { return slices.Contains(renumbered, o) })
}
