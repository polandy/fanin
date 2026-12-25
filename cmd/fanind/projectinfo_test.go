package main

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/palette"
)

const (
	projPlain    = "plain"
	projOverride = "override"
	projBadColor = "bad-color"
	hostNUC      = "nuc"
	forgeGitHub  = "github"
)

// projLanes is a serial_parallel lanes project.
const (
	projLanes = "lanes"
	// projOptimistic is a serial_parallel optimistic project.
	projOptimistic = "optimistic"
	laneBackend    = "backend"
)

// see SCENARIOS UI-6: the project info is read from the config; an unknown project or a colour the config cannot
// resolve is an error, never an entry with made-up facts. serial_parallel shows only when disjoint (CH-60) or lanes, with the lanes (CH-64).
func TestUI6_ProjectInfo(t *testing.T) {
	cfg := config.Config{
		Projects: []config.Project{
			{Name: projPlain, Host: hostNUC, Forge: forgeGitHub, WorkerKind: kindClaude, MaxParallel: 2,
				SerialParallel: config.SerialParallelOff, WorkerMaxWall: config.Duration(90 * time.Minute), ReviewTimeout: config.Duration(30 * time.Minute)},
			{Name: projOverride, Host: config.HostLocal, Forge: forgeGitHub, WorkerKind: kindOC, MaxParallel: 1,
				Color: palette.Teal, Serial: true, SerialParallel: config.SerialParallelDisjoint},
			{Name: projBadColor, Host: hostNUC, Forge: forgeGitHub, WorkerKind: kindMystery, Color: "Teal"},
			{Name: projLanes, Host: config.HostLocal, Forge: forgeGitHub, WorkerKind: kindOC, MaxParallel: 2,
				Color: palette.Teal, Serial: true, SerialParallel: config.SerialParallelLanes,
				Lanes: []config.Lane{{Name: "ui", Paths: []string{"web/**"}}, {Name: laneBackend}}},
			{Name: projOptimistic, Host: config.HostLocal, Forge: forgeGitHub, WorkerKind: kindOC, MaxParallel: 2,
				Color: palette.Teal, Serial: true, SerialParallel: config.SerialParallelOptimistic},
		},
		WorkerKinds: map[string]config.WorkerKind{kindClaude: {Runtime: config.RuntimeHerdr}, kindOC: {Runtime: runtimeNoTTY}},
	}
	resolve := projectInfo(cfg)
	for _, tc := range []struct {
		name, project string
		want          wire.ProjectInfo
		wantErr       error
	}{
		{"derived colour", projPlain, wire.ProjectInfo{Host: hostNUC, Forge: forgeGitHub, WorkerKind: kindClaude,
			Runtime: config.RuntimeHerdr, MaxParallel: 2, Color: palette.Derived(projPlain),
			ColorSource: wire.ColorDerived,
			StateBudgets: map[string]int64{string(model.TaskRunning): 5400, string(model.TaskGating): 1800,
				string(model.TaskPostMerge): 1800}}, nil},
		{"override colour", projOverride, wire.ProjectInfo{Host: config.HostLocal, Forge: forgeGitHub,
			WorkerKind: kindOC, Runtime: runtimeNoTTY, MaxParallel: 1, Color: palette.Teal,
			ColorSource: wire.ColorOverride, Serial: true, SerialParallel: config.SerialParallelDisjoint}, nil},
		{"CH-64_lanes", projLanes, wire.ProjectInfo{Host: config.HostLocal, Forge: forgeGitHub,
			WorkerKind: kindOC, Runtime: runtimeNoTTY, MaxParallel: 2, Color: palette.Teal,
			ColorSource: wire.ColorOverride, Serial: true, SerialParallel: config.SerialParallelLanes,
			Lanes: []string{"ui", laneBackend}, DefaultLane: laneBackend}, nil},
		{"CH-94_optimistic", projOptimistic, wire.ProjectInfo{Host: config.HostLocal, Forge: forgeGitHub,
			WorkerKind: kindOC, Runtime: runtimeNoTTY, MaxParallel: 2, Color: palette.Teal,
			ColorSource: wire.ColorOverride, Serial: true, SerialParallel: wire.SerialParallelOptimistic}, nil},
		{"unresolvable colour", projBadColor, wire.ProjectInfo{}, palette.ErrUnknown},
		{"left the config", projGone, wire.ProjectInfo{}, errProjectNotConfigured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolve(tc.project)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("projectInfo(%q) error = %v, want %v", tc.project, err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("projectInfo(%q) (-want +got):\n%s", tc.project, diff)
			}
		})
	}
}

// see SCENARIOS UI-4: projects of one config get distinct derived colours, and never a configured one.
func TestUI4_ProjectInfoColoursDistinct(t *testing.T) {
	var cfg config.Config
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		cfg.Projects = append(cfg.Projects, config.Project{Name: n, Host: hostNUC, Forge: forgeGitHub})
	}
	cfg.Projects[0].Color = palette.Derived("b")
	resolve := projectInfo(cfg)
	seen := map[string]string{}
	for _, p := range cfg.Projects {
		got, err := resolve(p.Name)
		if err != nil {
			t.Fatal(err)
		}
		if other, dup := seen[got.Color]; dup {
			t.Errorf("projects %q and %q share colour %q", other, p.Name, got.Color)
		}
		seen[got.Color] = p.Name
	}
}

// see SCENARIOS UI-R60: the project info names the models of the project's worker kind for the New task form.
func TestUIR60_ProjectInfoModels(t *testing.T) {
	models := []string{"opus", "haiku"}
	cfg := config.Config{
		Projects:    []config.Project{{Name: projPlain, Host: hostNUC, Forge: forgeGitHub, WorkerKind: kindClaude}},
		WorkerKinds: map[string]config.WorkerKind{kindClaude: {Runtime: config.RuntimeHerdr, Models: models}},
	}
	got, err := projectInfo(cfg)(projPlain)
	if err != nil {
		t.Fatalf("projectInfo: %v", err)
	}
	if diff := cmp.Diff(models, got.Models); diff != "" {
		t.Errorf("models (-want +got):\n%s", diff)
	}
}

// see SCENARIOS UI-41: a top-ranked project shows its rank; a normal one, or none, shows nothing.
func TestUI41ProjectInfoRank(t *testing.T) {
	cfg := config.Config{Projects: []config.Project{
		{Name: project, Rank: model.RankTop, Color: palette.Teal},
		{Name: "beta", Rank: model.RankNormal, Color: palette.Teal},
		{Name: projectGamma, Color: palette.Teal},
	}}
	resolve := projectInfo(cfg)
	for project, want := range map[string]string{project: "top", "beta": "", projectGamma: ""} {
		got, err := resolve(project)
		if err != nil {
			t.Fatal(err)
		}
		if got.Rank != want {
			t.Errorf("%s: Rank = %q, want %q", project, got.Rank, want)
		}
	}
}

// see SCENARIOS UI-38: the API reads the keeper through hostLoadsOf; without a keeper it has no block.
func TestUI38HostLoadsOfNilKeeper(t *testing.T) {
	if hostLoadsOf(nil) != nil {
		t.Error("hostLoadsOf(nil) is not nil, want no function without a keeper")
	}
	r := newLoadRig(t, config.PlacementObserve)
	if _, ok := hostLoadsOf(r.k)(loadHost); !ok {
		t.Error("hostLoadsOf(keeper) answered no block in observe mode")
	}
}
