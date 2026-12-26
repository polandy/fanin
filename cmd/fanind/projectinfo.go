package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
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
		color, source, err := api.ProjectColor(p.Name, projectColors(cfg))
		if err != nil {
			return wire.ProjectInfo{}, fmt.Errorf("project %q: %w", name, err)
		}
		var budgets map[string]int64
		for state, d := range map[model.TaskState]config.Duration{model.TaskRunning: p.WorkerMaxWall,
			model.TaskGating: p.ReviewTimeout, model.TaskPostMerge: p.ReviewTimeout} {
			if d.Std() > 0 {
				if budgets == nil {
					budgets = map[string]int64{}
				}
				budgets[string(state)] = int64(d.Std() / time.Second)
			}
		}
		var parallel, defLane string
		var lanes []string
		switch {
		case p.SerialParallel == config.SerialParallelDisjoint, p.SerialParallel == config.SerialParallelOptimistic:
			parallel = p.SerialParallel
		case p.LanesOn():
			parallel, lanes, defLane = p.SerialParallel, p.LaneNames(), p.DefaultLane()
		}
		var rank string
		if p.Rank == model.RankTop {
			rank = string(model.RankTop)
		}
		return wire.ProjectInfo{Rank: rank, StateBudgets: budgets, Host: p.Host, Forge: p.Forge, WorkerKind: p.WorkerKind,
			Models: cfg.WorkerKinds[p.WorkerKind].Models, Runtime: cfg.WorkerKinds[p.WorkerKind].Runtime, MaxParallel: p.MaxParallel, MaxActivePRs: p.MaxActivePRs, MaxParkedPRs: p.MaxParkedPRs, ReturnSlots: p.ReturnSlots, FixLaneSlots: p.FixLaneSlots, Serial: p.Serial, SerialParallel: parallel, Lanes: lanes, DefaultLane: defLane, SharedPaths: p.ScopeSharedPaths, Color: color,
			ColorSource: source}, nil
	}
}

// projectColors is the configured colour of every project by name, "" for none.
func projectColors(cfg config.Config) map[string]string {
	out := make(map[string]string, len(cfg.Projects))
	for _, p := range cfg.Projects {
		out[p.Name] = p.Color
	}
	return out
}
