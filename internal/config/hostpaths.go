package config

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

const (
	keyWorktreeDir = "worktree_dir"
	ptrHostPaths   = "/host_paths"
	// ruleHostPaths is a host_paths entry of a host the project does not list.
	ruleHostPaths = "host-paths-listed"
	// ruleHostPathsApart is a clone or worktree dir that host_paths puts into the way of another project on one host.
	ruleHostPathsApart = "host-paths-apart"
)

// HostDirs are the clone and the worktree directory of a project on one host; an empty one is the project's own.
type HostDirs struct {
	Path        string `yaml:"path,omitempty"`
	WorktreeDir string `yaml:"worktree_dir,omitempty"`
}

// OnHost is p bound to host, the bound one for an empty host: its Host, and with host_paths its Path and WorktreeDir.
// It is safe on a bound project.
func (p Project) OnHost(host string) Project {
	p.Host = cmp.Or(host, p.Host)
	if len(p.HostPaths) == 0 {
		return p
	}
	p.Own = p.own()
	d := p.HostPaths[cmp.Or(p.Host, HostLocal)]
	p.Path = cmp.Or(d.Path, p.Own.Path)
	p.WorktreeDir = cmp.Or(d.WorktreeDir, p.Own.WorktreeDir)
	return p
}

// own are the project file's own path and worktree_dir, also of a bound project.
func (p Project) own() HostDirs {
	if p.Own != (HostDirs{}) {
		return p.Own
	}
	return HostDirs{Path: p.Path, WorktreeDir: p.WorktreeDir}
}

// onControlHost is p with the Path and WorktreeDir of this host, its Host still the home.
func (p Project) onControlHost() Project {
	if len(p.HostPaths) == 0 {
		return p
	}
	home := p.Host
	p = p.OnHost(HostLocal)
	p.Host = home
	return p
}

// checkHostPaths refuses a host_paths entry of a host the project does not list.
func checkHostPaths(path string, p Project) error {
	for _, name := range slices.Sorted(maps.Keys(p.HostPaths)) {
		if !slices.Contains(p.HostNames(), name) {
			return refErr(path, pointer(ptrHostPaths, name), name, ruleHostPaths,
				"not a host of the project, which has "+strings.Join(p.HostNames(), ", "), "add "+name+" to hosts or drop the entry")
		}
	}
	return nil
}

// sharesDirs reports whether a clone or worktree path of a on one host is that of b on another.
func sharesDirs(a, b Project) bool {
	return slices.ContainsFunc(a.HostNames(), func(x string) bool {
		return slices.ContainsFunc(b.HostNames(), func(y string) bool {
			ax, by := a.OnHost(x), b.OnHost(y)
			return x != y && (ax.Path == by.Path || ax.TreeRoot() == by.TreeRoot())
		})
	})
}
