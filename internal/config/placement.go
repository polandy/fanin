package config

import "slices"

// PlacementLoad says what the load of a host does to a start there.
type PlacementLoad string

// The values of placement.load.
const (
	PlacementOff     PlacementLoad = "off"
	PlacementObserve PlacementLoad = "observe"
	PlacementEnforce PlacementLoad = "enforce"
)

// Placement is the placement block of fanin.yaml (docs/dev/spec/placement.md, The modes).
type Placement struct {
	Load PlacementLoad `yaml:"load"`
}

// Watches reports whether the load of a host is judged for its starts; the zero value does not.
func (p Placement) Watches() bool { return p.Load == PlacementObserve || p.Load == PlacementEnforce }

// ProjectNames returns the project names in config order.
func (c Config) ProjectNames() []string {
	out := make([]string, 0, len(c.Projects))
	for _, p := range c.Projects {
		out = append(out, p.Name)
	}
	return out
}

// ProjectsOn are the loop: fanin projects that may use host.
func (c Config) ProjectsOn(host string) []Project {
	var out []Project
	for _, p := range c.Projects {
		if p.Loop == LoopFanin && slices.Contains(p.namedHosts(), host) {
			out = append(out, p)
		}
	}
	return out
}

// namedHosts is HostNames with this host for a project that names none.
func (p Project) namedHosts() []string {
	if names := p.HostNames(); len(names) > 0 {
		return names
	}
	return []string{HostLocal}
}

// MaxWorkersOn is how many workers that hold a slot may live on host at a time: its max_workers, for this host local_max_workers, else
// the sum of max_parallel of the projects that may use it.
func (c Config) MaxWorkersOn(host string) int {
	limit := c.Hosts[host].MaxWorkers
	if host == HostLocal {
		limit = c.LocalMaxWorkers
	}
	if limit > 0 {
		return limit
	}
	for _, p := range c.ProjectsOn(host) {
		limit += p.MaxParallel
	}
	return limit
}
