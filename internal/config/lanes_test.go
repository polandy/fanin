package config

import (
	"errors"
	"strings"
	"testing"
)

// Strings the lane config tests share.
const (
	laneBackend = "backend"
	ptrLanes    = "/lanes"
	webGlob     = "internal/api/web/**"
)

// lanesYAML turns alpha into a serial_parallel lanes project with a ui lane and the default lane backend.
const lanesYAML = alphaYAML + `serial: true
serial_parallel: lanes
max_active_prs: 2
lanes:
  - name: ui
    paths: ["internal/api/web/**"]
  - name: backend
`

// see SCENARIOS CH-64, CH-67: lanes are read from the project and checked at validate.
func TestLanesConfig(t *testing.T) {
	t.Run("CH-64_lanes_are_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: lanesYAML}))
		p := mustProject(t, cfg, "alpha")
		if !p.LanesOn() || strings.Join(p.LaneNames(), ",") != "ui,backend" || p.DefaultLane() != laneBackend {
			t.Errorf("lanes = %+v (on %v, default %q), want ui and the default lane backend", p.Lanes, p.LanesOn(),
				p.DefaultLane())
		}
	})
	t.Run("CH-64_lanes_are_live", func(t *testing.T) {
		if got := projectClasses["lanes"]; got != ClassLive {
			t.Errorf("class of lanes = %v, want %v", got, ClassLive)
		}
	})
	refused := []struct {
		name, yaml string
		want       []string
	}{
		{"CH-67_lanes_without_serial_parallel_lanes", alphaYAML + "lanes:\n  - name: ui\n    paths: [web/]\n  - name: backend\n",
			[]string{ptrLanes, "serial_parallel: lanes"}},
		{"CH-67_serial_parallel_lanes_without_serial", strings.Replace(lanesYAML, "serial: true\n", "", 1),
			[]string{"/serial_parallel", "serial: true"}},
		{"CH-67_a_single_lane", strings.Replace(alphaYAML, "max_parallel: 2", "max_parallel: 1", 1) +
			"serial: true\nserial_parallel: lanes\nlanes:\n  - name: backend\n",
			[]string{ptrLanes, "fewer than 2 lanes"}},
		{"CH-67_a_lane_named_twice", strings.Replace(lanesYAML, "name: "+laneBackend, "name: ui", 1),
			[]string{"/lanes/1/name", "listed twice"}},
		{"CH-67_no_default_lane", strings.Replace(lanesYAML, "  - name: backend\n", "  - name: backend\n    paths: [cmd/]\n", 1),
			[]string{ptrLanes, "exactly one lane without paths"}},
		{"CH-67_two_default_lanes", strings.Replace(lanesYAML, "    paths: [\"internal/api/web/**\"]\n", "", 1),
			[]string{ptrLanes, "exactly one lane without paths"}},
		{"CH-67_a_bad_lane_path", strings.Replace(lanesYAML, webGlob, "/abs", 1),
			[]string{"/lanes/0/paths", "absolute"}},
		{"CH-67_max_parallel_other_than_the_lane_count", strings.Replace(lanesYAML, "max_parallel: 2", "max_parallel: 3", 1),
			[]string{"/max_parallel", "set max_parallel: 2"}},
		{"CH-67_max_active_prs_below_the_lane_count", strings.Replace(lanesYAML, "max_active_prs: 2", "max_active_prs: 1", 1),
			[]string{"/max_active_prs", "set max_active_prs: 2 or more"}},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: c.yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range append(c.want, "rule "+ruleLanes) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
	t.Run("CH-67_an_unknown_serial_parallel_is_refused", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "serial_parallel: lane\n"})))
		if err == nil || !strings.Contains(err.Error(), "serial_parallel") {
			t.Errorf("Load = %v, want an error naming serial_parallel", err)
		}
	})
}

// see SCENARIOS CH-65: a task's lane is the first lane whose paths cover all its code paths, else the default lane.
func TestLaneFor(t *testing.T) {
	cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: lanesYAML}))
	p := mustProject(t, cfg, "alpha")
	cases := []struct {
		name  string
		paths []string
		want  string
	}{
		{"CH-65_ui_paths_take_the_ui_lane", []string{"internal/api/web/app.js", "internal/api/web/*.css"}, "ui"},
		{"CH-65_shared_paths_do_not_count", []string{webGlob, "docs/user/operation.md",
			"docs/dev/spec/**", "cmd/fanin/testdata/x.golden", "quality/baseline.json"}, "ui"},
		{"CH-65_one_path_outside_the_ui_lane_takes_the_default_lane", []string{webGlob, "internal/api/x.go"},
			laneBackend},
		{"CH-65_a_broad_glob_takes_the_default_lane", []string{"internal/**"}, laneBackend},
		{"CH-65_backend_paths_take_the_default_lane", []string{"internal/sched/**"}, laneBackend},
		{"CH-65_only_shared_paths_take_the_default_lane", []string{"docs/user/configuration.md"}, laneBackend},
		{"CH-65_no_allowed_paths_take_the_default_lane", nil, laneBackend},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := p.LaneFor(c.paths); got != c.want {
				t.Errorf("LaneFor(%v) = %q, want %q", c.paths, got, c.want)
			}
		})
	}
	t.Run("CH-65_a_project_without_lanes_derives_none", func(t *testing.T) {
		if got := mustProject(t, cfg, "beta").LaneFor([]string{webGlob}); got != "" {
			t.Errorf("LaneFor = %q, want none", got)
		}
	})
	t.Run("CH-66_check_lane", func(t *testing.T) {
		if err := p.CheckLane("ui"); err != nil {
			t.Errorf("CheckLane(ui) = %v, want nil", err)
		}
		if err := p.CheckLane("web"); err == nil || !strings.Contains(err.Error(), "ui, backend") {
			t.Errorf("CheckLane(web) = %v, want an error naming the lanes", err)
		}
		if err := mustProject(t, cfg, "beta").CheckLane("ui"); err == nil || !strings.Contains(err.Error(), "runs no lanes") {
			t.Errorf("CheckLane on beta = %v, want runs no lanes", err)
		}
	})
}
