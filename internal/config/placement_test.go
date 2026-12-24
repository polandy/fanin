package config

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

const hostAWorkers = "    labels: [docker]\n"

// see SCENARIOS LD-1: placement is off without the key.
func TestLD1PlacementLoadKey(t *testing.T) {
	cases := []struct {
		name, extra string
		want        PlacementLoad
	}{
		{"no_block", "", PlacementOff},
		{"empty_block", "placement: {}\n", PlacementOff},
		{"off", "placement: {load: off}\n", PlacementOff},
		{"observe", "placement: {load: observe}\n", PlacementObserve},
		{"enforce", "placement: {load: enforce}\n", PlacementEnforce},
	}
	for _, tc := range cases {
		t.Run("LD-1_"+tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + tc.extra}))
			if cfg.Placement.Load != tc.want {
				t.Errorf("placement.load = %q, want %q", cfg.Placement.Load, tc.want)
			}
		})
	}
	t.Run("LD-1_another_value_is_refused", func(t *testing.T) {
		wantLoadError(t, with(map[string]string{fileFanin: faninYAML + "placement: {load: auto}\n"}), "/placement/load", "observe")
	})
}

// see SCENARIOS LD-9: enforce holds nothing until the hold is built, and says so.
func TestLD9EnforceWarnsThatItOnlyObserves(t *testing.T) {
	for load, want := range map[PlacementLoad]bool{PlacementObserve: false, PlacementEnforce: true} {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "placement: {load: " + string(load) + "}\n"}))
		if got := strings.Contains(strings.Join(cfg.Warnings(), "\n"), "placement.load: enforce"); got != want {
			t.Errorf("%s: warned = %v, want %v: %q", load, got, want, cfg.Warnings())
		}
	}
}

// see SCENARIOS LD-9: the worker limit of a host is its key, else the sum of its projects' max_parallel.
func TestLD9MaxWorkersOfAHost(t *testing.T) {
	cfg := Config{Hosts: map[string]Host{"a": {Name: "a"}, "b": {Name: "b", MaxWorkers: 9}},
		Projects: []Project{
			{Name: "p", Loop: LoopFanin, Host: "a", Hosts: []string{"a", "b", HostLocal}, MaxParallel: 2},
			{Name: "q", Loop: LoopFanin, Host: "a", MaxParallel: 3},
			{Name: "r", Loop: LoopBash, Host: "a", MaxParallel: 50},
			{Name: "s", Loop: LoopFanin, MaxParallel: 4},
		}}
	for host, want := range map[string]int{"a": 5, "b": 9, HostLocal: 6, "gone": 0} {
		if got := cfg.MaxWorkersOn(host); got != want {
			t.Errorf("MaxWorkersOn(%s) = %d, want %d", host, got, want)
		}
	}
	cfg.LocalMaxWorkers = 1
	if got := cfg.MaxWorkersOn(HostLocal); got != 1 {
		t.Errorf("MaxWorkersOn(local) = %d, want local_max_workers 1", got)
	}
}

// see SCENARIOS LD-9: the worker limits and placement.load follow a reload.
func TestLD9PlacementKeysAreLive(t *testing.T) {
	old, _ := mustLoad(t, gammaTree("host: host-a\n"))
	files := gammaTree("host: host-a\n")
	files[fileFanin] = faninYAML + "placement: {load: observe}\nlocal_max_workers: 3\n"
	files[fileHosts] = strings.Replace(twoHostsYAML, hostAWorkers, hostAWorkers+"    max_workers: 6\n", 1)
	next, _ := mustLoad(t, files)
	next.Store = old.Store
	got := map[string]Class{}
	for _, c := range Diff(old, next) {
		got[c.Key] = c.Class
	}
	if d := cmp.Diff(map[string]Class{"placement": ClassLive, "local_max_workers": ClassLive, rhHosts: ClassLive}, got); d != "" {
		t.Errorf("classes (-want +got):\n%s", d)
	}
	kept := KeepRestartOnly(next, old)
	if kept.Placement.Load != PlacementObserve || kept.LocalMaxWorkers != 3 || kept.MaxWorkersOn("host-a") != 6 {
		t.Errorf("after a reload: load %q, local %d, host-a %d; want observe, 3 and 6", kept.Placement.Load,
			kept.LocalMaxWorkers, kept.MaxWorkersOn("host-a"))
	}
}

func TestLD9MaxWorkersIsAtLeastOne(t *testing.T) {
	wantLoadError(t, with(map[string]string{fileFanin: faninYAML + "local_max_workers: 0\n"}), "/local_max_workers")
	files := gammaTree("host: host-a\n")
	files[fileHosts] = strings.Replace(twoHostsYAML, hostAWorkers, hostAWorkers+"    max_workers: 0\n", 1)
	wantLoadError(t, files, "/hosts/host-a/max_workers")
}

// see SCENARIOS LD-18: the rank of a project that waits for a host's free slot.
func TestLD18ProjectRank(t *testing.T) {
	for _, tc := range []struct {
		name, extra string
		want        model.ProjectRank
	}{
		{"no_key", "", model.RankNormal},
		{"normal", "rank: normal\n", model.RankNormal},
		{"top", "rank: top\n", model.RankTop},
	} {
		t.Run("LD-18_"+tc.name, func(t *testing.T) {
			if got := loadGamma(t, "host: host-a\n"+tc.extra).Rank; got != tc.want {
				t.Errorf("rank = %q, want %q", got, tc.want)
			}
		})
	}
	for name, value := range map[string]string{"another_value": `"urgent"`, "empty": `""`, "capitals": `"Top"`} {
		t.Run("LD-18_"+name+"_is_refused", func(t *testing.T) {
			// The error names the project's file, the key, the value and the values to use instead.
			wantLoadError(t, gammaTree("host: host-a\nrank: "+value+"\n"), fileLDGamma, "at /rank", "got "+value, "'top', 'normal'")
		})
	}
}

// see SCENARIOS LD-18: a changed rank is live, a spelled-out default is no change.
func TestLD18RankIsLive(t *testing.T) {
	old, _ := mustLoad(t, gammaTree("host: host-a\n"))
	for rank, want := range map[string][]Change{
		"normal": nil,
		"top":    {{Key: "projects.gamma.rank", Class: ClassLive}},
	} {
		next, _ := mustLoad(t, gammaTree("host: host-a\nrank: "+rank+"\n"))
		next.Store = old.Store
		if d := cmp.Diff(want, Diff(old, next)); d != "" {
			t.Errorf("rank: %s: changes (-want +got):\n%s", rank, d)
		}
		if p, _ := KeepRestartOnly(next, old).Project("gamma"); string(p.Rank) != rank {
			t.Errorf("after a reload rank = %q, want %q", p.Rank, rank)
		}
	}
}
