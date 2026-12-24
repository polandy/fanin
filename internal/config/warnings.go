package config

import "fmt"

// EnforceObserves is the warning of placement.load: enforce until the hold is built.
const EnforceObserves = "placement.load: enforce holds no start yet and records what observe does; set observe"

// Warnings lists what is valid but defeats its purpose; config validate prints each (SCENARIOS CH-12).
func (c Config) Warnings() []string {
	var out []string
	for _, p := range c.Projects {
		if p.MaxActivePRs <= p.MaxParallel {
			out = append(out, fmt.Sprintf("project %s: max_active_prs (%d) is not greater than max_parallel (%d); a gating "+
				"task still holds a PR place, so the queue gains nothing while CI and review run; raise max_active_prs",
				p.Name, p.MaxActivePRs, p.MaxParallel))
		}
	}
	if c.Placement.Load == PlacementEnforce {
		out = append(out, EnforceObserves)
	}
	return out
}
