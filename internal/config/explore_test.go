package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const (
	ptrExplore         = "/explore"
	ptrExploreSchedule = "/explore/schedule"
)

const exploreYAML = "explore:\n  tool: bombadil\n  launch: scripts/explore-up.sh\n  cleanup: scripts/explore-down.sh\n"

// TestLoadExploreEX1 covers SCENARIOS EX-1: the explore block validates and gets its defaults; a project
// without it is unchanged.
func TestLoadExploreEX1(t *testing.T) {
	t.Run("EX-1_defaults_and_absent_block", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + exploreYAML}))
		want := &Explore{
			Tool: ExploreToolBombadil, Specs: []string{}, Schedule: "0 2 * * *", TimeLimit: Duration(20 * time.Minute),
			Launch: Command{"scripts/explore-up.sh"}, Cleanup: Command{"scripts/explore-down.sh"},
			LaunchTimeout: Duration(5 * time.Minute), DenyURLs: []string{}, Confirm: true, KeepDays: 30,
			KeepBytes: "2GiB", MaxTimeLimit: Duration(2 * time.Hour),
		}
		if diff := cmp.Diff(want, cfg.Projects[0].Explore); diff != "" {
			t.Errorf("explore (-want +got):\n%s", diff)
		}
		if cfg.Projects[1].Explore != nil {
			t.Errorf("beta explore = %+v, want none", cfg.Projects[1].Explore)
		}
	})
	t.Run("EX-1_full_block_and_argv_form", func(t *testing.T) {
		full := alphaYAML + "explore:\n  tool: bombadil\n  specs: [explore/login.ts]\n  schedule: \"30 3 * * *\"\n" +
			"  time_limit: 45m\n  launch: [scripts/up.sh, --seed, \"7\"]\n  cleanup: scripts/down.sh now\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: full}))
		e := cfg.Projects[0].Explore
		if e == nil {
			t.Fatal("explore missing")
		}
		if diff := cmp.Diff([]string{"explore/login.ts"}, e.Specs); diff != "" {
			t.Errorf("specs (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(Command{"scripts/up.sh", "--seed", "7"}, e.Launch); diff != "" {
			t.Errorf("launch (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff(Command{"scripts/down.sh", "now"}, e.Cleanup); diff != "" {
			t.Errorf("cleanup (-want +got):\n%s", diff)
		}
		if e.TimeLimit != Duration(45*time.Minute) || e.Schedule != "30 3 * * *" {
			t.Errorf("time_limit %v schedule %q", e.TimeLimit.Std(), e.Schedule)
		}
		h, m, err := e.TimeOfDay()
		if err != nil || h != 3 || m != 30 {
			t.Errorf("TimeOfDay = %d:%d, %v; want 3:30", h, m, err)
		}
	})
}

// TestLoadExploreRefusedEX1 covers SCENARIOS EX-1: every bad value fails the load naming the key and the value.
func TestLoadExploreRefusedEX1(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       []string
	}{
		{"EX-1_unknown_key", exploreYAML + "  colour: blue\n", []string{ptrExplore, unknownKey}},
		{"EX-1_unknown_tool", strings.Replace(exploreYAML, "bombadil", "fuzzy", 1), []string{"/explore/tool", "fuzzy"}},
		{"EX-1_missing_tool", "explore:\n  launch: a.sh\n  cleanup: b.sh\n", []string{ptrExplore, "tool"}},
		{"EX-1_missing_launch", "explore:\n  tool: bombadil\n  cleanup: b.sh\n", []string{ptrExplore, "launch"}},
		{"EX-1_missing_cleanup", "explore:\n  tool: bombadil\n  launch: a.sh\n", []string{ptrExplore, "cleanup"}},
		{"EX-1_empty_launch", strings.Replace(exploreYAML, "scripts/explore-up.sh", "[]", 1), []string{"/explore/launch"}},
		{"EX-1_bad_time", exploreYAML + "  schedule: \"25:00\"\n", []string{ptrExploreSchedule, "25:00"}},
		{"EX-1_bad_cron_hour", exploreYAML + "  schedule: \"0 24 * * *\"\n", []string{ptrExploreSchedule, ruleExploreSchedule}},
		{"EX-1_not_daily", exploreYAML + "  schedule: \"0 2 * * 1\"\n", []string{ptrExploreSchedule, "0 2 * * 1"}},
		{"EX-1_bad_duration", exploreYAML + "  time_limit: later\n", []string{"/explore/time_limit", "later"}},
		{"EX-1_time_limit_over_cap", exploreYAML + "  time_limit: 3h\n", []string{"/explore/time_limit", ruleExploreTimeLimit}},
		{"EX-1_max_over_ceiling", exploreYAML + "  max_time_limit: 48h\n", []string{"/explore/max_time_limit", ruleExploreTimeLimit}},
		{"EX-1_absolute_spec", exploreYAML + "  specs: [/etc/x.ts]\n", []string{"/explore/specs/0", ruleExploreSpec}},
		{"EX-1_escaping_spec", exploreYAML + "  specs: [../x.ts]\n", []string{"/explore/specs/0", ruleExploreSpec}},
		{"EX-1_bad_deny_regexp", exploreYAML + "  deny_urls: [\"(\"]\n", []string{"/explore/deny_urls/0", ruleRegexp}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load: %v, want ErrInvalid", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
	t.Run("EX-1_explore_not_a_default", func(t *testing.T) {
		files := with(map[string]string{fileFanin: faninYAML + "  explore:\n    tool: bombadil\n"})
		_, err := Load(writeTree(t, files))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), ptrDefaults) {
			t.Fatalf("Load: %v, want ErrInvalid at %s", err, ptrDefaults)
		}
	})
}
