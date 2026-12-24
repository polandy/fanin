package config

import (
	"cmp"
	"maps"
	pathpkg "path"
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

// checkHostDirsApart refuses what host_paths makes two loop: fanin projects share on one host: a clone, a clone or
// worktree dir inside the other's clone, or the names of their worktrees. A shared worktree dir with clones of two
// names is fine, and a pair without host_paths is left to the rules it had.
func (c Config) checkHostDirsApart(path string, p Project) error {
	if p.Loop != LoopFanin {
		return nil
	}
	for _, o := range c.Projects {
		if o.Name == p.Name || o.Loop != LoopFanin || len(p.HostPaths)+len(o.HostPaths) == 0 {
			continue
		}
		for _, host := range p.HostNames() {
			if !slices.Contains(o.HostNames(), host) {
				continue
			}
			mine, theirs := p.OnHost(host), o.OnHost(host)
			what := dirsClash(mine, theirs)
			if what == "" {
				continue
			}
			ptr, key := "/path", "path"
			if p.HostPaths[host] != (HostDirs{}) {
				ptr, key = pointer(ptrHostPaths, host), "host_paths."+host
			}
			return refErr(path, ptr, mine.Path, ruleHostPathsApart, "the clone of project "+p.Name+" on host "+host+", and "+what+
				" of project "+o.Name+" on host "+host+" ("+theirs.Path+"); fanind tells the worktrees of a host apart by path",
				"give "+p.Name+" or "+o.Name+" another "+key+" or worktree_dir on "+host)
		}
	}
	return nil
}

// dirsClash names how the dirs of a and b, both bound to one host, are in each other's way, "" when they are not.
func dirsClash(a, b Project) string {
	// A path is compared as the file system reads it, not as it is written.
	a.Path, b.Path = pathpkg.Clean(a.Path), pathpkg.Clean(b.Path)
	if a.WorktreeDir != "" {
		a.WorktreeDir = pathpkg.Clean(a.WorktreeDir)
	}
	if b.WorktreeDir != "" {
		b.WorktreeDir = pathpkg.Clean(b.WorktreeDir)
	}
	switch {
	case a.Path == b.Path:
		return "also the clone"
	case within(a.Path, b.Path):
		return "inside the clone"
	case within(b.Path, a.Path):
		return "around the clone"
	case within(a.treeDir(), b.Path):
		return "its worktree dir " + a.treeDir() + " is inside the clone"
	case within(b.treeDir(), a.Path):
		return "it holds the worktree dir " + b.treeDir()
	case a.TreeRoot() == b.TreeRoot():
		return "its worktrees " + a.TreeRoot() + "* are also those"
	}
	return ""
}

// treeDir is the directory the worktrees of p are in.
func (p Project) treeDir() string { return pathpkg.Dir(p.TreeRoot()) }

// within reports whether dir is root or below it.
func within(dir, root string) bool {
	return dir == root || strings.HasPrefix(dir, strings.TrimSuffix(root, "/")+"/")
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
