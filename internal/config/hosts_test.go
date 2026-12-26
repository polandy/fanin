package config

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	fileLDGamma = "projects/gamma.yaml"

	hostB    = "host-b"
	labelGPU = "gpu"

	twoHostsYAML = `hosts:
  host-a:
    address: host-a.example.com
    fanin_path: /usr/local/bin/fanin
    workdir: /srv/fanin
    tunnel_port: 7421
    labels: [docker]
  host-b:
    address: host-b.example.com
    fanin_path: /usr/local/bin/fanin
    workdir: /srv/fanin
    tunnel_port: 7422
    labels: [gpu]
`
	ldGammaYAML = `path: /srv/gamma
forge: github
loop: fanin
worker_runtime: hc
max_parallel: 1
`
)

// gammaTree is the base tree with two worker hosts and gamma, whose extra lines follow ldGammaYAML.
func gammaTree(extra string) map[string]string {
	return with(map[string]string{fileHosts: twoHostsYAML, fileLDGamma: ldGammaYAML + extra})
}

func loadGamma(t *testing.T, extra string) Project {
	t.Helper()
	cfg, _ := mustLoad(t, gammaTree(extra))
	p, ok := cfg.Project("gamma")
	if !ok {
		t.Fatal("no project gamma")
	}
	return p
}

func wantLoadError(t *testing.T, files map[string]string, want ...string) {
	t.Helper()
	_, err := Load(writeTree(t, files))
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Load error = %v, want ErrInvalid", err)
	}
	for _, s := range want {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q lacks %q", err, s)
		}
	}
}

// see SCENARIOS LD-15: the hosts list, its home and the old host key.
func TestLD15HostsList(t *testing.T) {
	t.Run("LD-15_first_entry_is_the_home", func(t *testing.T) {
		p := loadGamma(t, "hosts: [host-b, host-a]\n")
		if p.Host != "host-b" || !cmp.Equal(p.Hosts, []string{hostB, rhHostA}) {
			t.Errorf("host %q, hosts %v", p.Host, p.Hosts)
		}
	})
	t.Run("LD-15_host_means_a_list_of_one", func(t *testing.T) {
		one, _ := mustLoad(t, gammaTree("host: host-a\n"))
		list, _ := mustLoad(t, gammaTree("hosts: [host-a]\n"))
		p, _ := one.Project("gamma")
		if !cmp.Equal(p.Hosts, []string{rhHostA}) {
			t.Errorf("hosts = %v", p.Hosts)
		}
		list.Store = one.Store
		if d := Diff(one, list); len(d) != 0 {
			t.Errorf("Diff = %v, want none", d)
		}
	})
	for _, tc := range []struct {
		name, extra string
		want        []string
	}{
		{"LD-15_host_and_hosts_together", "host: host-a\nhosts: [host-a]\n", []string{rhGamma, "/hosts", "host and hosts"}},
		{"LD-15_neither_host_nor_hosts", "", []string{rhGamma, rhHosts}},
		{"LD-15_empty_list", "hosts: []\n", []string{rhGamma, rhHosts}},
		{"LD-15_duplicate", "hosts: [host-a, host-a]\n", []string{rhGamma, rhHosts}},
		{"LD-15_unknown_host", "hosts: [host-a, host-z]\n", []string{rhGamma, "/hosts/1", "host-z", ruleHostKnown}},
		{"LD-15_remote_rules_for_a_local_home", "hosts: [local, host-a]\nworker_runtime: herdr\n", []string{rhGamma, ruleRemoteHostRuntime, rhHostA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := gammaTree(tc.extra)
			if tc.name == "LD-15_remote_rules_for_a_local_home" {
				files[fileLDGamma] = strings.Replace(ldGammaYAML, "worker_runtime: hc\n", "", 1) + tc.extra
			}
			wantLoadError(t, files, tc.want...)
		})
	}
	t.Run("LD-15_a_second_host_without_worker_keys", func(t *testing.T) {
		files := gammaTree("hosts: [host-a, host-b]\n")
		files[fileHosts] = strings.Replace(twoHostsYAML, "    tunnel_port: 7422\n", "", 1)
		wantLoadError(t, files, rhGamma, hostB, "tunnel_port", ruleRemoteHostKeys)
	})
	t.Run("LD-15_an_observe_only_second_host", func(t *testing.T) {
		files := gammaTree("hosts: [host-a, host-b]\n")
		files[fileHosts] = twoHostsYAML + "    observe: true\n"
		wantLoadError(t, files, rhGamma, hostB, ruleHostObserve)
	})
	t.Run("LD-15_two_hosts_with_one_mirror_dir", func(t *testing.T) {
		files := gammaTree("hosts: [host-a, host-b]\n")
		files[fileHosts] = strings.ReplaceAll(twoHostsYAML, "    labels:", "    mirror_dir: mirrors/shared\n    labels:")
		wantLoadError(t, files, rhGamma, rhHostA, "host-b", "mirrors/shared", "give each")
	})
	t.Run("LD-15_shared_clone_path_across_hosts", func(t *testing.T) {
		files := gammaTree("hosts: [host-a, host-b]\n")
		files["projects/delta.yaml"] = ldGammaYAML + "hosts: [host-a, host-b]\n"
		wantLoadError(t, files, ruleRemoteHostPath, "/srv/gamma")
	})
	t.Run("LD-15_one_shared_single_host_may_share_a_path", func(t *testing.T) {
		files := gammaTree("hosts: [host-a]\n")
		files["projects/delta.yaml"] = ldGammaYAML + "host: host-a\n"
		mustLoad(t, files)
	})
}

// see SCENARIOS LD-15: labels, needs and the load-time refusal.
func TestLD15Needs(t *testing.T) {
	t.Run("LD-15_needs_are_the_union", func(t *testing.T) {
		p := loadGamma(t, "hosts: [host-a, host-b]\nneeds: [docker]\n"+
			"needs_rules: [{label: macos, needs: [os:darwin, docker]}, {label: cuda, needs: [arch:arm64]}]\n")
		for _, tc := range []struct {
			labels, own, want []string
		}{
			{nil, nil, []string{LabelDocker}},
			{[]string{"macos"}, nil, []string{LabelDocker, "os:darwin"}},
			{[]string{"macos", "cuda"}, []string{labelGPU, LabelDocker}, []string{"arch:arm64", LabelDocker, labelGPU, "os:darwin"}},
		} {
			if d := cmp.Diff(tc.want, p.TaskNeeds(tc.labels, tc.own)); d != "" {
				t.Errorf("needs of %v and %v (-want +got):\n%s", tc.labels, tc.own, d)
			}
		}
	})
	t.Run("LD-15_no_needs", func(t *testing.T) {
		if got := loadGamma(t, "host: host-a\n").TaskNeeds([]string{"x"}, nil); len(got) != 0 {
			t.Errorf("needs = %v", got)
		}
	})
	t.Run("LD-15_local_labels_meet_a_need", func(t *testing.T) {
		files := gammaTree("host: local\nneeds: [browser]\n")
		files[fileFanin] = faninYAML + "local_labels: [browser]\n"
		cfg, _ := mustLoad(t, files)
		if !cmp.Equal(cfg.LocalLabels, []string{"browser"}) || !cmp.Equal(cfg.Hosts["host-a"].Labels, []string{LabelDocker}) {
			t.Errorf("local_labels %v, labels %v", cfg.LocalLabels, cfg.Hosts["host-a"].Labels)
		}
	})
	t.Run("LD-15_measured_needs_are_not_judged_at_load", func(t *testing.T) {
		loadGamma(t, "host: host-a\nneeds: [os:darwin]\nneeds_rules: [{label: m, needs: [arch:arm64]}]\n")
	})
	for _, tc := range []struct {
		name, extra string
		want        []string
	}{
		{"LD-15_default_need_no_host_has", "hosts: [host-a, host-b]\nneeds: [browser]\n", []string{rhGamma, "/needs", "browser", "labels"}},
		{"LD-15_default_needs_no_one_host_has", "hosts: [host-a, host-b]\nneeds: [docker, gpu]\n", []string{rhGamma, "/needs", labelGPU}},
		{"LD-15_rule_no_host_can_meet", "hosts: [host-a]\nneeds_rules: [{label: cuda, needs: [gpu]}]\n", []string{rhGamma, "/needs_rules/0", "gpu"}},
		{"LD-15_rule_beside_the_default", "hosts: [host-a, host-b]\nneeds: [docker]\nneeds_rules: [{label: cuda, needs: [gpu]}]\n", []string{rhGamma, "/needs_rules/0", "gpu"}},
		{"LD-15_upper_case_need", "host: host-a\nneeds: [Docker]\n", []string{rhGamma, "Docker", ruleLabel}},
		{"LD-15_need_with_a_space", "host: host-a\nneeds: [\"a b\"]\n", []string{rhGamma, "a b", ruleLabel}},
		{"LD-15_too_long_need", "host: host-a\nneeds: [" + strings.Repeat("a", 64) + "]\n", []string{rhGamma, ruleLabel}},
		{"LD-15_rule_without_needs", "host: host-a\nneeds_rules: [{label: x}]\n", []string{rhGamma, "needs_rules"}},
		{"LD-15_rule_with_empty_needs", "host: host-a\nneeds_rules: [{label: x, needs: []}]\n", []string{rhGamma, "needs_rules"}},
	} {
		t.Run(tc.name, func(t *testing.T) { wantLoadError(t, gammaTree(tc.extra), tc.want...) })
	}
	for _, tc := range []struct{ name, label string }{
		{"LD-15_measured_label_written", "os:linux"}, {"LD-15_measured_arch_written", "arch:amd64"},
		{"LD-15_upper_case_label", "Docker"}, {"LD-15_label_with_a_space", "\"a b\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := gammaTree("host: host-a\n")
			files[fileHosts] = strings.Replace(twoHostsYAML, "[docker]", "["+tc.label+"]", 1)
			wantLoadError(t, files, "host-a", "labels", ruleLabel)
			files = gammaTree("host: host-a\n")
			files[fileFanin] = faninYAML + "local_labels: [" + tc.label + "]\n"
			wantLoadError(t, files, "local_labels", ruleLabel)
		})
	}
}

// see SCENARIOS LD-15: what a reload takes live.
func TestLD15ReloadClasses(t *testing.T) {
	old, _ := mustLoad(t, gammaTree("host: host-a\n"))
	files := gammaTree("hosts: [host-a, host-b]\nneeds: [docker]\nneeds_rules: [{label: m, needs: [os:darwin]}]\nhost_check: go version\n")
	files[fileFanin] = faninYAML + "local_labels: [docker]\n"
	files[fileHosts] = strings.Replace(twoHostsYAML, "[docker]", "[docker, browser]", 1)
	next, _ := mustLoad(t, files)
	next.Store = old.Store
	got := map[string]Class{}
	for _, c := range Diff(old, next) {
		got[c.Key] = c.Class
	}
	want := map[string]Class{
		"local_labels": ClassLive, "hosts": ClassLive,
		"projects.gamma.hosts": ClassRestart, "projects.gamma.needs": ClassLive,
		"projects.gamma.needs_rules": ClassLive, "projects.gamma.host_check": ClassLive,
	}
	if d := cmp.Diff(want, got); d != "" {
		t.Errorf("classes (-want +got):\n%s", d)
	}
	kept, _ := KeepRestartOnly(next, old).Project("gamma")
	if !cmp.Equal(kept.Hosts, []string{"host-a"}) || kept.HostCheck != "go version" {
		t.Errorf("kept hosts %v, host_check %q", kept.Hosts, kept.HostCheck)
	}
}
