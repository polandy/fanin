package config

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	hpFar   = "  host-b:\n    path: /data/gamma\n    worktree_dir: /data/trees\n"
	hpBoth  = "hosts: [local, host-b]\nhost_paths:\n" + hpFar
	hpOwn   = "/srv/gamma"
	hpThere = "/data/gamma"
	hpTrees = "/data/trees"
	// hpDir is the file's own worktree dir.
	hpDir = "/srv/trees"
)

func dirsOf(p Project) HostDirs { return HostDirs{Path: p.Path, WorktreeDir: p.WorktreeDir} }

// see SCENARIOS LD-21: a host entry gives the project another clone and worktree dir on that host.
func TestLD21HostPaths(t *testing.T) {
	own, there := HostDirs{Path: hpOwn}, HostDirs{Path: hpThere, WorktreeDir: hpTrees}
	for _, tc := range []struct {
		name, extra string
		control     HostDirs
		on          map[string]HostDirs
	}{
		{"LD-21_a_host_without_an_entry_has_the_projects_own", hpBoth, own,
			map[string]HostDirs{HostLocal: own, hostB: there}},
		{"LD-21_the_entry_of_local_is_what_the_control_host_reads",
			"hosts: [host-b, local]\nworktree_dir: /srv/trees\nhost_paths:\n  local:\n    path: /data/gamma\n",
			HostDirs{Path: hpThere, WorktreeDir: hpDir},
			map[string]HostDirs{hostB: {Path: hpOwn, WorktreeDir: hpDir},
				HostLocal: {Path: hpThere, WorktreeDir: hpDir}}},
		{"LD-21_without_local_the_control_host_reads_the_projects_own",
			"hosts: [host-a, host-b]\nhost_paths:\n" + hpFar, own, map[string]HostDirs{rhHostA: own, hostB: there}},
		{"LD-21_a_key_left_out_of_an_entry_is_the_projects_own",
			"hosts: [host-a, host-b]\nhost_paths:\n  host-b:\n    worktree_dir: /data/trees\n", own,
			map[string]HostDirs{hostB: {Path: hpOwn, WorktreeDir: hpTrees}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := loadGamma(t, tc.extra)
			if diff := cmp.Diff(tc.control, dirsOf(p)); diff != "" {
				t.Errorf("the control host's (-want +got):\n%s", diff)
			}
			for host, want := range tc.on {
				bound := p.OnHost(host)
				if diff := cmp.Diff(want, dirsOf(bound)); diff != "" || bound.Host != host {
					t.Errorf("on %s: host %q (-want +got):\n%s", host, bound.Host, diff)
				}
				for other, want := range tc.on {
					again := bound.OnHost(other)
					if diff := cmp.Diff(want, dirsOf(again)); diff != "" {
						t.Errorf("on %s after %s (-want +got):\n%s", other, host, diff)
					}
				}
				if diff := cmp.Diff(dirsOf(bound), dirsOf(bound.OnHost(""))); diff != "" {
					t.Errorf("no host keeps the bound one (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestLD21HostPathsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        []string
	}{
		{"LD-21_a_host_the_project_does_not_list", "hosts: [local, host-b]\nhost_paths:\n  host-a:\n    path: /data/gamma\n",
			[]string{"/host_paths/host-a", ruleHostPaths, rhHosts}},
		{"LD-21_a_host_beside_a_host_key", "host: host-a\nhost_paths:\n" + hpFar, []string{"/host_paths/host-b", ruleHostPaths}},
		{"LD-21_a_relative_path", "hosts: [host-b]\nhost_paths:\n  host-b:\n    path: data/gamma\n",
			[]string{"/host_paths/host-b/path"}},
		{"LD-21_a_relative_worktree_dir", "hosts: [host-b]\nhost_paths:\n  host-b:\n    worktree_dir: trees\n",
			[]string{"/host_paths/host-b/worktree_dir"}},
		{"LD-21_an_empty_entry", "hosts: [host-b]\nhost_paths:\n  host-b: {}\n", []string{"/host_paths/host-b"}},
		{"LD-21_an_unknown_key_in_an_entry", "hosts: [host-b]\nhost_paths:\n  host-b:\n    colour: blue\n",
			[]string{"colour"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantLoadError(t, gammaTree(tc.extra), tc.want...)
		})
	}
	t.Run("LD-21_no_project_on_another_host_has_the_clone_of_a_host_entry", func(t *testing.T) {
		files := gammaTree("hosts: [host-a]\n")
		files["projects/delta.yaml"] = strings.Replace(ldGammaYAML, hpOwn, "/srv/delta", 1) +
			"hosts: [host-b]\nhost_paths:\n  host-b:\n    path: /srv/gamma\n"
		wantLoadError(t, files, ruleRemoteHostPath, "delta", "gamma")
	})
}

// see SCENARIOS LD-21, CR-4: moving a clone or worktree dir of a host needs a restart.
func TestLD21HostPathsNeedARestart(t *testing.T) {
	const withDir = "worktree_dir: " + hpDir + "\n" + hpBoth
	old, _ := mustLoad(t, gammaTree(withDir))
	for name, extra := range map[string]string{
		"LD-21_the_entry":            strings.Replace(withDir, hpThere, "/data/moved", 1),
		"LD-21_the_dropped_entry":    "worktree_dir: " + hpDir + "\nhosts: [local, host-b]\n",
		"LD-21_the_own_worktree_dir": strings.Replace(withDir, hpDir, "/srv/moved", 1),
	} {
		t.Run(name, func(t *testing.T) {
			next := sameDir(t, old, gammaTree(extra))
			if d := Diff(old, next); !hasClass(d, ClassRestart) {
				t.Errorf("Diff = %v, want a restart-only change", d)
			}
			kept, _ := KeepRestartOnly(next, old).Project("gamma")
			was, _ := old.Project("gamma")
			for _, host := range []string{HostLocal, hostB} {
				if diff := cmp.Diff(dirsOf(was.OnHost(host)), dirsOf(kept.OnHost(host))); diff != "" {
					t.Errorf("on %s after the reload (-want +got):\n%s", host, diff)
				}
			}
		})
	}
}

// see SCENARIOS LD-21: after host_paths is resolved no two projects have one clone, a clone or worktree dir inside
// the other's clone, or the same worktree names on one host.
func TestLD21NoTwoProjectsShareTheDirsOfAHost(t *testing.T) {
	const (
		onLocal  = "hosts: [local]\n"
		onB      = "hosts: [host-b]\n"
		localIs  = onLocal + "host_paths:\n  local:\n"
		ownTrees = "worktree_dir: " + hpDir + "\n"
	)
	delta := func(extra string) string { return strings.Replace(ldGammaYAML, hpOwn, "/srv/delta", 1) + extra }
	for _, tc := range []struct {
		name, gamma, delta string
		host               string
	}{
		{"LD-21_the_clone_of_another_project_on_this_host", onLocal, localIs + "    path: /srv/gamma\n", HostLocal},
		{"LD-21_the_clone_of_another_project_on_a_worker_host", onB, onB + "host_paths:\n  host-b:\n    path: /srv/gamma\n", hostB},
		{"LD-21_a_clone_inside_another_projects_clone", onLocal, localIs + "    path: /srv/gamma/sub\n", HostLocal},
		{"LD-21_a_clone_around_another_projects_clone", onLocal, localIs + "    path: /srv\n", HostLocal},
		{"LD-21_a_worktree_dir_inside_another_projects_clone", onLocal, localIs + "    worktree_dir: /srv/gamma/trees\n", HostLocal},
		{"LD-21_the_clone_of_another_project_written_another_way", onLocal,
			localIs + "    path: /srv/x/../gamma\n    worktree_dir: /data/trees\n", HostLocal},
		{"LD-21_the_clone_of_another_project_with_a_slash_at_its_end", onLocal,
			localIs + "    path: /srv/gamma/\n    worktree_dir: /data/trees\n", HostLocal},
		{"LD-21_the_worktree_names_of_another_project", ownTrees + onLocal,
			localIs + "    path: /data/gamma\n    worktree_dir: " + hpDir + "\n", HostLocal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := gammaTree(tc.gamma)
			files["projects/delta.yaml"] = delta(tc.delta)
			wantLoadError(t, files, ruleHostPathsApart, "delta", "gamma", "host "+tc.host)
		})
	}
	for name, d := range map[string]string{
		"LD-21_a_shared_worktree_dir_with_two_clones_loads": localIs + "    worktree_dir: " + hpDir + "\n",
		"LD-21_without_host_paths_nothing_new_is_refused":   onLocal + ownTrees,
	} {
		t.Run(name, func(t *testing.T) {
			files := gammaTree(ownTrees + onLocal)
			files["projects/delta.yaml"] = delta(d)
			mustLoad(t, files)
		})
	}
	t.Run("LD-21_two_projects_without_host_paths_in_one_clone_load_as_before", func(t *testing.T) {
		files := gammaTree(onLocal)
		files["projects/delta.yaml"] = ldGammaYAML + onLocal
		mustLoad(t, files)
	})
}
