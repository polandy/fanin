package config

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	remoteHostsYAML = hostsYAML + "    fanin_path: /usr/local/bin/fanin\n    workdir: /srv/fanin\n    tunnel_port: 7421\n"
	gammaYAML       = "path: /srv/gamma\nhost: host-a\nforge: github\nloop: fanin\nworker_runtime: hc\nmax_parallel: 1\n"
	fileGamma       = "projects/gamma.yaml"
	rhHostA         = "host-a"
	rhGamma         = "gamma"
	rhOpencode      = `"opencode"`
	rhPtrFallback   = "/fallback"
	rhPtrVerifyRun  = "/verify_run"
	// rhVerifyHomeRule and rhVerifyHomeFix are the rule and the fix of a verify_run whose first host is a worker host.
	rhVerifyHomeRule = "verify-run-home-local"
	rhVerifyHomeFix  = "put local first in hosts"
	rhAddrA          = "host-a.example.com"
	rhHosts          = "hosts"
	rhPtrHost        = "/host"
)

func remoteTree(hosts, gamma string) map[string]string {
	files := baseTree()
	files[fileHosts], files[fileGamma] = hosts, gamma
	return files
}

// see SCENARIOS RH-32, RH-33, RH-34
// TestLoadRemoteHostKeysRH5 covers SCENARIOS RH-5 and RH-6: the host keys load, a worker host without them, with a
// clashing tunnel port, a bad runtime or kind, a verify_run away from the control host or a bad mirror_dir is refused
// naming key, value and fix.
func TestLoadRemoteHostKeysRH5(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hosts string
		gamma string
		file  string
		want  []string
	}{
		{"RH-5_missing_fanin_path", strings.Replace(remoteHostsYAML, "    fanin_path: /usr/local/bin/fanin\n", "", 1), gammaYAML,
			fileGamma, []string{rhPtrHost, `"` + rhHostA + `"`, ruleRemoteHostKeys, "fanin_path"}},
		{"RH-5_missing_workdir", strings.Replace(remoteHostsYAML, "    workdir: /srv/fanin\n", "", 1), gammaYAML,
			fileGamma, []string{"workdir", ruleRemoteHostKeys}},
		{"RH-5_missing_tunnel_port", strings.Replace(remoteHostsYAML, "    tunnel_port: 7421\n", "", 1), gammaYAML,
			fileGamma, []string{"tunnel_port", ruleRemoteHostKeys}},
		{"RH-5_names_the_project", strings.Replace(remoteHostsYAML, "    workdir: /srv/fanin\n", "", 1), gammaYAML, fileGamma,
			[]string{rhGamma, ruleRemoteHostKeys}},
		{"RH-5_bare_host", hostsYAML, gammaYAML, fileGamma, []string{rhPtrHost, rhGamma, ruleRemoteHostKeys}},
		{"RH-5_worker_runtime_herdr", remoteHostsYAML, strings.Replace(gammaYAML, "hc", "herdr", 1), fileGamma,
			[]string{"/worker_runtime", `"herdr"`, ruleRemoteHostRuntime, "worker_runtime: hc"}},
		{"RH-32_worker_runtime_herdr", remoteHostsYAML, strings.Replace(gammaYAML, "hc", "herdr", 1), fileGamma,
			[]string{"/worker_runtime", "remote-runtime-hc"}},
		{"RH-32_no_worker_runtime", remoteHostsYAML, strings.Replace(gammaYAML, "worker_runtime: hc\n", "", 1), fileGamma,
			[]string{"/worker_runtime", "remote-runtime-hc"}},
		{"RH-33_opencode_kind", remoteHostsYAML, gammaYAML + "worker_kind: opencode\n", fileGamma, []string{"remote-no-opencode"}},
		{"RH-33_opencode_fallback", remoteHostsYAML, gammaYAML + "fallback: opencode\n", fileGamma, []string{"remote-no-opencode"}},
		{"RH-34_verify_run_on_a_worker_host_only", remoteHostsYAML, gammaYAML + verifyRunSkillYAML, fileGamma,
			[]string{rhPtrVerifyRun, rhVerifyHomeRule, rhVerifyHomeFix}},
		{"RH-5_opencode_kind", remoteHostsYAML, gammaYAML + "worker_kind: opencode\n", fileGamma,
			[]string{"/worker_kind", rhOpencode, ruleRemoteHostKind}},
		{"RH-5_opencode_fallback", remoteHostsYAML, gammaYAML + "fallback: opencode\n", fileGamma,
			[]string{rhPtrFallback, rhOpencode, ruleRemoteHostKind}},
		{"RH-5_tunnel_port_twice", remoteHostsYAML + "  host-b:\n    address: b.example.com\n    tunnel_port: 7421\n", gammaYAML,
			fileHosts, []string{"/hosts/host-b/tunnel_port", "7421", ruleTunnelPort, rhHostA}},
		{"RH-5_tunnel_port_below_1024", strings.Replace(remoteHostsYAML, "7421", "80", 1), gammaYAML, fileHosts,
			[]string{"/hosts/host-a/tunnel_port"}},
		{"RH-5_unknown_host_key", remoteHostsYAML + "    colour: blue\n", gammaYAML, fileHosts, []string{unknownKey}},
		{"RH-5_relative_workdir", strings.Replace(remoteHostsYAML, "/srv/fanin", "fanin", 1), gammaYAML, fileHosts,
			[]string{"/hosts/host-a/workdir"}},
		{"RH-5_relative_fanin_path", strings.Replace(remoteHostsYAML, "/usr/local/bin/fanin", "fanin", 1), gammaYAML, fileHosts,
			[]string{"/hosts/host-a/fanin_path"}},
		{"RH-6_absolute_mirror_dir", remoteHostsYAML + "    mirror_dir: /var/mirrors\n", gammaYAML, fileHosts,
			[]string{"/hosts/host-a/mirror_dir", `"/var/mirrors"`, ruleMirrorDir}},
		{"RH-6_mirror_dir_with_dotdot", remoteHostsYAML + "    mirror_dir: ../x\n", gammaYAML, fileHosts,
			[]string{"/hosts/host-a/mirror_dir", ruleMirrorDir}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, remoteTree(tc.hosts, tc.gamma)))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, s := range append([]string{tc.file}, tc.want...) {
				if !strings.Contains(err.Error(), s) {
					t.Errorf("error %q lacks %q", err, s)
				}
			}
		})
	}
}

// see SCENARIOS RH-34: verify_run and worker hosts go together when the control host is the project's first host.
func TestRH34VerifyRunNeedsTheControlHostAsHome(t *testing.T) {
	t.Run("RH-34_the_control_host_first_loads_with_worker_hosts", func(t *testing.T) {
		p := loadGamma(t, "hosts: [local, host-a, host-b]\n"+verifyRunSkillYAML)
		if p.VerifyRun == nil || p.Host != HostLocal {
			t.Fatalf("project = %+v, want verify_run and home %s", p, HostLocal)
		}
		if diff := cmp.Diff([]string{rhHostA, "host-b"}, p.RemoteHosts()); diff != "" {
			t.Errorf("worker hosts (-want +got):\n%s", diff)
		}
	})
	t.Run("RH-34_a_worker_host_first_is_refused_naming_the_fix", func(t *testing.T) {
		wantLoadError(t, gammaTree("hosts: [host-a, local]\n"+verifyRunSkillYAML), rhPtrVerifyRun, rhVerifyHomeRule,
			rhHostA, rhVerifyHomeFix)
	})
	t.Run("RH-34_the_control_host_alone_loads_as_before", func(t *testing.T) {
		if p := loadGamma(t, "hosts: [local]\n"+verifyRunSkillYAML); p.VerifyRun == nil || len(p.RemoteHosts()) != 0 {
			t.Errorf("project = %+v, want verify_run and no worker host", p)
		}
	})
}

// TestRemoteHostPassesRH5 covers SCENARIOS RH-5 and RH-6: a valid worker host passes the remote rules, mirror_dir
// defaults to mirrors/<host>, and a host without the keys loads while only loop: bash projects use it.
func TestRemoteHostPassesRH5(t *testing.T) {
	t.Run("RH-5_valid_remote_loop_project_passes_the_remote_rules", func(t *testing.T) {
		files := remoteTree(remoteHostsYAML+"    mirror_dir: m/a\n", gammaYAML)
		cfg, _ := mustLoad(t, files)
		want := Host{Name: rhHostA, Address: rhAddrA, FaninPath: "/usr/local/bin/fanin", Workdir: "/srv/fanin",
			TunnelPort: 7421, MirrorDir: "m/a"}
		if diff := cmp.Diff(want, cfg.Hosts["host-a"]); diff != "" {
			t.Errorf("host (-want +got):\n%s", diff)
		}
		if p, ok := cfg.Project(rhGamma); !ok || p.Loop != LoopFanin || p.Host != rhHostA {
			t.Errorf("project = %+v, want gamma loaded with loop: fanin on %s", p, rhHostA)
		}
	})
	t.Run("RH-6_mirror_dir_defaults_under_the_state_dir", func(t *testing.T) {
		cfg, _ := mustLoad(t, remoteTree(remoteHostsYAML, strings.Replace(gammaYAML, "loop: fanin\n", "", 1)))
		if got := cfg.Hosts["host-a"].MirrorDir; got != "mirrors/host-a" {
			t.Errorf("MirrorDir = %q, want mirrors/host-a", got)
		}
	})
	t.Run("RH-5_host_without_keys_loads_for_loop_bash_projects", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if h := cfg.Hosts["host-a"]; h.FaninPath != "" || h.TunnelPort != 0 {
			t.Errorf("host = %+v, want no remote keys", h)
		}
	})
	t.Run("RH-5_local_loop_fanin_needs_no_keys", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		p := cfg.Projects[0]
		p.Loop = LoopFanin
		if err := cfg.checkRemoteHost(fileAlpha, p); err != nil {
			t.Errorf("checkRemoteHost(local) = %v, want nil", err)
		}
	})
	t.Run("RH-5_loop_bash_project_on_a_bare_host_needs_no_keys", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if err := cfg.checkRemoteHost(fileBeta, cfg.Projects[1]); err != nil {
			t.Errorf("checkRemoteHost(bash) = %v, want nil", err)
		}
	})
}

// TestDiffRemoteHostKeysRH5 covers SCENARIOS RH-5 and CR-4: the host keys are restart-only, so a reload names the
// change and keeps the old value, while address stays live.
func TestDiffRemoteHostKeysRH5(t *testing.T) {
	old := Config{Hosts: map[string]Host{"h": {Name: "h", Address: "a", FaninPath: "/f", Workdir: "/w", TunnelPort: 7421, MirrorDir: "m"}}}
	for _, tc := range []struct {
		name string
		edit func(*Host)
		want []Change
	}{
		{"RH-5_fanin_path", func(h *Host) { h.FaninPath = "/g" }, []Change{{"hosts.h.fanin_path", ClassRestart}}},
		{"RH-5_workdir", func(h *Host) { h.Workdir = "/x" }, []Change{{"hosts.h.workdir", ClassRestart}}},
		{"RH-5_tunnel_port", func(h *Host) { h.TunnelPort = 7422 }, []Change{{"hosts.h.tunnel_port", ClassRestart}}},
		{"RH-6_mirror_dir", func(h *Host) { h.MirrorDir = "n" }, []Change{{"hosts.h.mirror_dir", ClassRestart}}},
		{"RH-5_address_stays_live", func(h *Host) { h.Address = "b" }, []Change{{rhHosts, ClassLive}}},
		{"RH-5_both", func(h *Host) { h.Address, h.Workdir = "b", "/x" },
			[]Change{{rhHosts, ClassLive}, {"hosts.h.workdir", ClassRestart}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := Config{Hosts: map[string]Host{"h": old.Hosts["h"]}}
			h := next.Hosts["h"]
			tc.edit(&h)
			next.Hosts["h"] = h
			if diff := cmp.Diff(tc.want, Diff(old, next)); diff != "" {
				t.Errorf("Diff (-want +got):\n%s", diff)
			}
			kept := KeepRestartOnly(next, old).Hosts["h"]
			if !slices.Equal([]string{kept.FaninPath, kept.Workdir, kept.MirrorDir}, []string{"/f", "/w", "m"}) || kept.TunnelPort != 7421 {
				t.Errorf("kept = %+v, want the old restart-only keys", kept)
			}
			if tc.name == "RH-5_address_stays_live" && kept.Address != "b" {
				t.Errorf("kept address = %q, want the new live value b", kept.Address)
			}
		})
	}
}

// TestRemoteHostPathRH5 covers SCENARIOS RH-5: two loop: fanin projects on different hosts never share a clone or
// worktree path, as fanind tells worktrees apart by path.
func TestRemoteHostPathRH5(t *testing.T) {
	gamma := strings.Replace(gammaYAML, "/srv/gamma", "/path/to/alpha", 1)
	for _, tc := range []struct{ name, gamma, alpha string }{
		{"same_clone_path", gamma + "worktree_dir: /srv/w\n", ""},
		{"same_worktree_path", gammaYAML + "worktree_dir: /srv/w\n", "worktree_dir: /srv/w\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := remoteTree(remoteHostsYAML, tc.gamma)
			alpha := alphaYAML
			if tc.alpha != "" {
				alpha = strings.Replace(alpha, "/path/to/alpha", "/other/gamma", 1) + tc.alpha
			}
			files[fileAlpha] = alpha
			mustLoad(t, files)
			files[fileAlpha] += "loop: fanin\n"
			_, err := Load(writeTree(t, files))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), ruleRemoteHostPath) ||
				!strings.Contains(err.Error(), "alpha") {
				t.Errorf("Load = %v, want ErrInvalid by %s naming alpha", err, ruleRemoteHostPath)
			}
		})
	}
}

// see SCENARIOS RH-3
func TestControlMasterKeyRH3(t *testing.T) {
	cfg, _ := mustLoad(t, remoteTree(remoteHostsYAML+"    control_master: true\n", strings.Replace(gammaYAML, "loop: fanin\n", "", 1)))
	if !cfg.Hosts[rhHostA].ControlMaster {
		t.Fatal("control_master: true not loaded")
	}
	if cfg, _ := mustLoad(t, baseTree()); cfg.Hosts[rhHostA].ControlMaster {
		t.Error("control_master defaults to true, want false")
	}
	old := map[string]Host{"h": {Name: "h", Address: "a"}}
	next := map[string]Host{"h": {Name: "h", Address: "a", ControlMaster: true}}
	if diff := cmp.Diff([]Change{{"hosts.h.control_master", ClassRestart}}, diffHosts(old, next)); diff != "" {
		t.Errorf("changes (-want +got):\n%s", diff)
	}
	if keepHostKeys(next, old)["h"].ControlMaster || liveHosts(next)["h"].ControlMaster {
		t.Error("control_master must be restart-only")
	}
}
