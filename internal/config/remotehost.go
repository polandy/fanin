package config

import (
	"cmp"
	"fmt"
	"maps"
	pathpkg "path"
	"slices"
	"strings"
)

// Host is a worker host; Local marks this host, Observe one that is shown in the fleet view only (ST-6).
type Host struct {
	Name    string `yaml:"name"`
	Address string `yaml:"address,omitempty"`
	Local   bool   `yaml:"local"`
	Observe bool   `yaml:"observe,omitempty"`
	// FaninPath, Workdir, TunnelPort and MirrorDir are the keys of a remote worker host (RH-5, RH-6); restart-only.
	FaninPath  string `yaml:"fanin_path,omitempty"`
	Workdir    string `yaml:"workdir,omitempty"`
	TunnelPort int    `yaml:"tunnel_port,omitempty"`
	MirrorDir  string `yaml:"mirror_dir,omitempty"`
	// ControlMaster shares one ssh connection per host (RH-3); restart-only.
	ControlMaster bool `yaml:"control_master,omitempty"`
	// Labels are the owner's statement of what the host offers.
	Labels []string `yaml:"labels,omitempty"`
	// MaxWorkers is the host's worker limit, 0 when unset; Config.MaxWorkersOn has the default.
	MaxWorkers int `yaml:"max_workers,omitempty"`
}

type hostsFile struct {
	Hosts map[string]struct {
		Address    string `yaml:"address"`
		Observe    bool   `yaml:"observe"`
		FaninPath  string `yaml:"fanin_path"`
		Workdir    string `yaml:"workdir"`
		TunnelPort int    `yaml:"tunnel_port"`
		MirrorDir  string `yaml:"mirror_dir"`
		// ControlMaster is the control_master key.
		ControlMaster bool     `yaml:"control_master"`
		Labels        []string `yaml:"labels"`
		MaxWorkers    int      `yaml:"max_workers"`
	} `yaml:"hosts"`
}

// addTo adds every host of the file to out, with its defaults.
func (f hostsFile) addTo(out map[string]Host) {
	for name, h := range f.Hosts {
		out[name] = Host{Name: name, Address: h.Address, Observe: h.Observe, FaninPath: h.FaninPath, Workdir: h.Workdir,
			TunnelPort: h.TunnelPort, MirrorDir: cmp.Or(h.MirrorDir, DefaultMirrorDirPrefix+name), ControlMaster: h.ControlMaster,
			Labels: h.Labels, MaxWorkers: h.MaxWorkers}
	}
}

// Rule names of the remote worker host checks (RH-5, RH-6).
const (
	ruleRemoteHostKeys      = "remote-host-keys"
	ruleRemoteHostRuntime   = "remote-runtime-hc"
	ruleRemoteHostKind      = "remote-no-opencode"
	ruleRemoteHostVerifyRun = "remote-no-verify-run"
	ruleRemoteHostPath      = "remote-host-path"
	ruleTunnelPort          = "tunnel-port-unique"
	ruleMirrorDir           = "mirror-dir"
)

// DefaultMirrorDirPrefix is what a host's mirror_dir defaults to, followed by the host name (RH-6).
const DefaultMirrorDirPrefix = "mirrors/"

// RemoteHosts are the hosts other than this one that p, a loop: fanin project, may run workers on.
func (p Project) RemoteHosts() []string {
	if p.Loop != LoopFanin {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(p.HostNames()), func(h string) bool { return h == HostLocal })
}

// checkRemoteHost checks a loop: fanin project with a remote host: each host carries the worker keys, the runtime is
// hc, the kind is Claude, there is no verify_run (RH-5) and no project on another host shares its clone path.
func (c Config) checkRemoteHost(path string, p Project) error {
	remotes := p.RemoteHosts()
	if len(remotes) == 0 {
		return nil
	}
	for _, name := range remotes {
		h := c.Hosts[name]
		for _, k := range []struct {
			key string
			set bool
		}{{"fanin_path", h.FaninPath != ""}, {"workdir", h.Workdir != ""}, {"tunnel_port", h.TunnelPort != 0}} {
			if !k.set {
				return refErr(path, c.hostPointer(path, p, name), name, ruleRemoteHostKeys, "a host without "+k.key+" in "+fileHosts+
					", needed by loop: "+LoopFanin+" project "+projectOfPath(path), "set "+k.key+" on host "+name+" in "+fileHosts)
			}
		}
	}
	on := strings.Join(remotes, ", ")
	if p.WorkerRuntime != WorkerRuntimeHC {
		return refErr(path, "/worker_runtime", p.WorkerRuntime, ruleRemoteHostRuntime, "not run on remote host "+on,
			"set worker_runtime: "+WorkerRuntimeHC)
	}
	for _, k := range []struct{ ptr, kind string }{{"/worker_kind", p.WorkerKind}, {"/fallback", p.Fallback}} {
		if k.kind == WorkerKindOpencode {
			return refErr(path, k.ptr, k.kind, ruleRemoteHostKind, "not run on remote host "+on+", which takes Claude workers only",
				"use a Claude kind or host "+HostLocal)
		}
	}
	if p.VerifyRun != nil {
		return refErr(path, "/verify_run", p.VerifyRun.Skill, ruleRemoteHostVerifyRun, "not run on remote host "+on+": the verify run starts on "+HostLocal,
			"drop verify_run or use host "+HostLocal)
	}
	for _, o := range c.Projects {
		if o.Name != p.Name && o.Loop == LoopFanin && hostsDiffer(p, o) && (o.Path == p.Path || o.TreeRoot() == p.TreeRoot()) {
			return refErr(path, "/path", p.Path, ruleRemoteHostPath, "also the clone or worktree path of project "+o.Name+" on host "+
				strings.Join(o.HostNames(), ", ")+"; fanind tells worktrees apart by path", "give the clone on "+on+" another path")
		}
	}
	return nil
}

// hostsDiffer reports whether some host of a is not some host of b.
func hostsDiffer(a, b Project) bool {
	return slices.ContainsFunc(a.HostNames(), func(x string) bool {
		return slices.ContainsFunc(b.HostNames(), func(y string) bool { return x != y })
	})
}

// hostPointer is where the project file names host: /host, or its entry of /hosts.
func (c Config) hostPointer(path string, p Project, host string) string {
	if c.at(projectFile(projectOfPath(path)), ptrHosts) == "" {
		return ptrHost
	}
	return pointer(ptrHosts, fmt.Sprint(slices.Index(p.HostNames(), host)))
}

// TreeRoot is what the path of every worktree of p starts with, before the task: <worktree dir>/<repo>-.
func (p Project) TreeRoot() string {
	dir := p.WorktreeDir
	if dir == "" {
		dir = pathpkg.Dir(p.Path)
	}
	return pathpkg.Join(dir, pathpkg.Base(p.Path)) + "-"
}

// checkHostKeys checks each host's mirror_dir and that no two hosts share a tunnel_port.
func (c Config) checkHostKeys(path string) error {
	ports := map[int]string{}
	for _, name := range slices.Sorted(maps.Keys(c.Hosts)) {
		h := c.Hosts[name]
		if err := checkStatedLabels(path, pointer("/hosts", name, "labels"), h.Labels); err != nil {
			return err
		}
		if h.MirrorDir != "" && (pathpkg.IsAbs(h.MirrorDir) || slices.Contains(strings.Split(h.MirrorDir, "/"), "..")) {
			return refErr(path, pointer("/hosts", name, "mirror_dir"), h.MirrorDir, ruleMirrorDir, "absolute or with ..",
				"give a path under the state dir, such as mirrors/"+name)
		}
		if h.TunnelPort == 0 {
			continue
		}
		if other, ok := ports[h.TunnelPort]; ok {
			return refErr(path, pointer("/hosts", name, "tunnel_port"), fmt.Sprint(h.TunnelPort), ruleTunnelPort,
				"already the tunnel_port of host "+other, "give each host its own port")
		}
		ports[h.TunnelPort] = name
	}
	return nil
}

// liveHosts is hosts with the restart-only keys cleared, what the live "hosts" class compares.
func liveHosts(hosts map[string]Host) map[string]Host {
	out := make(map[string]Host, len(hosts))
	for n, h := range hosts {
		h.FaninPath, h.Workdir, h.TunnelPort, h.MirrorDir, h.ControlMaster = "", "", 0, "", false
		out[n] = h
	}
	return out
}

// diffHosts lists a restart change per host key that differs on a host in both.
func diffHosts(old, next map[string]Host) []Change {
	var out []Change
	for _, n := range slices.Sorted(maps.Keys(next)) {
		o, ok := old[n]
		if !ok {
			continue
		}
		h := next[n]
		for _, k := range []struct {
			key     string
			changed bool
		}{{"fanin_path", o.FaninPath != h.FaninPath}, {"workdir", o.Workdir != h.Workdir}, {"tunnel_port", o.TunnelPort != h.TunnelPort},
			{"mirror_dir", o.MirrorDir != h.MirrorDir}, {"control_master", o.ControlMaster != h.ControlMaster}} {
			if k.changed {
				out = append(out, Change{Key: "hosts." + n + "." + k.key, Class: ClassRestart})
			}
		}
	}
	return out
}

// keepHostKeys returns next's hosts with the restart-only keys of a host in both taken from old.
func keepHostKeys(next, old map[string]Host) map[string]Host {
	out := make(map[string]Host, len(next))
	for n, h := range next {
		if o, ok := old[n]; ok {
			h.FaninPath, h.Workdir, h.TunnelPort, h.MirrorDir = o.FaninPath, o.Workdir, o.TunnelPort, o.MirrorDir
			h.ControlMaster = o.ControlMaster
		}
		out[n] = h
	}
	return out
}
