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

// projectInfo resolves a project's host, forge, worker kind, runtime, slots and colour from cfg (SCENARIOS UI-6).
func projectInfo(cfg config.Config) api.ProjectResolver {
	return func(name string) (wire.ProjectInfo, error) {
		p, ok := cfg.Project(name)
		if !ok {
			return wire.ProjectInfo{}, fmt.Errorf("%w: %q; add projects/%s.yaml or let its tasks finish",
				errProjectNotConfigured, name, name)
		}
		color, err := p.EffectiveColor()
		if err != nil {
			return wire.ProjectInfo{}, fmt.Errorf("project %q: %w", name, err)
		}
		source := wire.ColorDerived
		if p.Color != "" {
			source = wire.ColorOverride
		}
		return wire.ProjectInfo{Host: p.Host, Forge: p.Forge, WorkerKind: p.WorkerKind,
			Runtime: cfg.WorkerKinds[p.WorkerKind].Runtime, MaxParallel: p.MaxParallel, Color: color,
			ColorSource: source}, nil
	}
}
