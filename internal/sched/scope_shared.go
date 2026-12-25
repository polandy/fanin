package sched

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/scope"
)

// prFilesOutside reads the files of target with r and returns those outside allowed, less the shared paths the PR
// tightens; a forge without patches leaves them outside (SCENARIOS SC-34).
func prFilesOutside(ctx context.Context, r gate.Reader, target gate.Target, allowed, shared []string) ([]string,
	error) {
	files, err := r.Files(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, err
	}
	out := scope.Outside(allowed, files)
	pr, ok := r.(forge.Patches)
	if !ok || !slices.ContainsFunc(out, func(f string) bool { return slices.Contains(shared, f) }) {
		return out, nil
	}
	patches, err := pr.Patches(ctx, target.Repo, target.Number)
	if err != nil {
		return nil, fmt.Errorf("sched: read the diff of %s#%d for its shared paths: %w", target.Repo, target.Number, err)
	}
	return scope.DropTightened(shared, out, patches), nil
}

// withoutRenumbered returns outside less the files the verdict of fanin/scope took as renumbered: the widening
// reader judges them exactly as the gate did (SCENARIOS CH-102, CH-104).
func withoutRenumbered(outside []string, v scope.Verdict) []string {
	renumbered := scope.RenumberedPaths(v.Implied)
	return slices.DeleteFunc(outside, func(o string) bool { return slices.Contains(renumbered, o) })
}
