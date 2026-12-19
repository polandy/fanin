package config

// HostOf returns the host p runs on; local is this host.
func (c Config) HostOf(p Project) Host {
	if p.Host == HostLocal {
		return Host{Name: HostLocal, Local: true}
	}
	return c.Hosts[p.Host]
}
