package sched

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/notify"
)

// fillOptional gives each nil optional callback and logger a no-op, so the code calls them without a nil check.
func (d *Deps) fillOptional() {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Notify == nil {
		d.Notify = notify.NewLog(d.Log)
	}
	if d.Beat == nil {
		d.Beat = func() {}
	}
	if d.Waiting == nil {
		d.Waiting = func() {}
	}
	if d.BeforeSpawn == nil {
		d.BeforeSpawn = func(model.TaskID) {}
	}
	if d.Placer == nil {
		d.Placer = placeOff{}
	}
	if d.Loads != nil {
		d.Placer = watched{Placer: d.Placer, loads: d.Loads}
	}
}

// checkRequiredDeps names every required Deps field left nil for the loop: fanin projects the scheduler drives
// (spec: docs/dev/spec/sched.md, Required dependencies). With no such project nothing is required.
func checkRequiredDeps(d Deps, projects []config.Project) error {
	if len(projects) == 0 {
		return nil
	}
	var missing []string
	need := func(field string, nilValue bool) {
		if nilValue {
			missing = append(missing, "Deps."+field)
		}
	}
	need("Store", d.Store == nil)
	need("Runtime", d.Runtime == nil)
	need("Picker", d.Picker == nil)
	need("Files", d.Files == nil)
	need("Clock", d.Clock == nil)
	if anyOpencode(projects) {
		need("OCDeliver", d.OCDeliver == nil)
		need("OCReview", d.OCReview == nil)
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s unset; wire each in cmd/fanind (schedDepsForges)", ErrMissingDep, strings.Join(missing, ", "))
}

// anyOpencode reports whether a project can run an opencode worker: as its kind, its fallback or a quota candidate.
func anyOpencode(projects []config.Project) bool {
	for _, p := range projects {
		if p.WorkerKind == config.WorkerKindOpencode || p.Fallback == config.WorkerKindOpencode || p.ReviewKind == config.WorkerKindOpencode {
			return true
		}
		for _, c := range p.QuotaFallback {
			if c.Kind == config.WorkerKindOpencode {
				return true
			}
		}
	}
	return false
}
