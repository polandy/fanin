package config

import "slices"

// HostOf returns the host p runs on; local is this host.
func (c Config) HostOf(p Project) Host {
	if p.Host == HostLocal {
		return Host{Name: HostLocal, Local: true}
	}
	return c.Hosts[p.Host]
}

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
