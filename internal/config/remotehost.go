package config

import (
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
		ControlMaster bool `yaml:"control_master"`
	} `yaml:"hosts"`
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

// isRemoteLoop reports whether p runs loop: fanin workers on a host other than this one.
func (p Project) isRemoteLoop() bool { return p.Loop == LoopFanin && p.Host != HostLocal }

// checkRemoteHost checks a loop: fanin project on a remote host: the host carries the worker keys, the runtime is
// hc, the kind is Claude, there is no verify_run (RH-5) and no project of another host shares its clone path.
func (c Config) checkRemoteHost(path string, p Project) error {
	if !p.isRemoteLoop() {
		return nil
	}
	h := c.Hosts[p.Host]
	for _, k := range []struct {
		key string
		set bool
	}{{"fanin_path", h.FaninPath != ""}, {"workdir", h.Workdir != ""}, {"tunnel_port", h.TunnelPort != 0}} {
		if !k.set {
			return refErr(path, "/host", p.Host, ruleRemoteHostKeys, "a host without "+k.key+" in "+fileHosts+", needed by loop: "+
				LoopFanin+" project "+projectOfPath(path), "set "+k.key+" on host "+p.Host+" in "+fileHosts)
		}
	}
	if p.WorkerRuntime != WorkerRuntimeHC {
		return refErr(path, "/worker_runtime", p.WorkerRuntime, ruleRemoteHostRuntime, "not run on remote host "+p.Host,
			"set worker_runtime: "+WorkerRuntimeHC)
	}
	for _, k := range []struct{ ptr, kind string }{{"/worker_kind", p.WorkerKind}, {"/fallback", p.Fallback}} {
		if k.kind == WorkerKindOpencode {
			return refErr(path, k.ptr, k.kind, ruleRemoteHostKind, "not run on remote host "+p.Host+", which takes Claude workers only",
				"use a Claude kind or host "+HostLocal)
		}
	}
	if p.VerifyRun != nil {
		return refErr(path, "/verify_run", p.VerifyRun.Skill, ruleRemoteHostVerifyRun, "not run on remote host "+p.Host+": the verify run starts on "+HostLocal,
			"drop verify_run or use host "+HostLocal)
	}
	for _, o := range c.Projects {
		if o.Loop == LoopFanin && o.Host != p.Host && (o.Path == p.Path || o.TreeRoot() == p.TreeRoot()) {
			return refErr(path, "/path", p.Path, ruleRemoteHostPath, "also the clone or worktree path of project "+o.Name+" on host "+o.Host+
				"; fanind tells worktrees apart by path", "give the clone on "+p.Host+" another path")
		}
	}
	return nil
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
