package main

import (
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
)

// errProjectNotConfigured is a project the store names but the config no longer has.
var errProjectNotConfigured = errors.New("project not in the config")

// projectInfo resolves a project's host, forge, worker kind, runtime, slots and colour from the current config
// (SCENARIOS UI-6).
func projectInfo(src config.Source) api.ProjectResolver {
	return func(name string) (wire.ProjectInfo, error) {
		cfg := src.Current()
		p, ok := cfg.Project(name)
		if !ok {
			return wire.ProjectInfo{}, fmt.Errorf("%w: %q; add projects/%s.yaml or let its tasks finish",
				errProjectNotConfigured, name, name)
		}
		color, source, err := api.ProjectColor(p.Name, p.Color)
		if err != nil {
			return wire.ProjectInfo{}, fmt.Errorf("project %q: %w", name, err)
		}
		return wire.ProjectInfo{Host: p.Host, Forge: p.Forge, WorkerKind: p.WorkerKind,
			Runtime: cfg.WorkerKinds[p.WorkerKind].Runtime, MaxParallel: p.MaxParallel, MaxActivePRs: p.MaxActivePRs, MaxParkedPRs: p.MaxParkedPRs, Color: color,
			ColorSource: source}, nil
	}
}
