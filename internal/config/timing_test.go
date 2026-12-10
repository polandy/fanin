package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// violationKeys returns the key pair of each violation of cfg.
func violationKeys(cfg Config) [][2]string {
	var out [][2]string
	for _, v := range cfg.TimingViolations() {
		out = append(out, v.Keys)
	}
	return out
}

// TestTimingViolationsCH43 covers SCENARIOS CH-43: one test per timing relation of the spec list; each violation
// names both keys and a fix, a default config has none.
func TestTimingViolationsCH43(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  [2]string
	}{
		{"CH-43_stall_after_must_stay_below_worker_timeout", map[string]string{fileAlpha: alphaYAML + "stall_after: 50m\n"},
			[2]string{"stall_after", "worker_timeout"}},
		{"CH-43_worker_timeout_must_not_exceed_worker_max_wall", map[string]string{fileAlpha: alphaYAML + "worker_max_wall: 30m\n"},
			[2]string{"worker_timeout", "worker_max_wall"}},
		{"CH-43_loop_stall_after_must_not_fire_before_stall_after", map[string]string{fileAlpha: alphaYAML + "loop_stall_after: 5m\n"},
			[2]string{"loop_stall_after", "stall_after"}},
		{"CH-43_verify_timeout_must_not_exceed_push_verify_timeout", map[string]string{fileAlpha: alphaYAML + "verify_timeout: 1h\n"},
			[2]string{"verify_timeout", "push_verify_timeout"}},
		{"CH-43_drain_timeout_must_cover_review_timeout", map[string]string{fileFanin: faninYAML + "drain_timeout: 20m\n"},
			[2]string{"drain_timeout", "review_timeout"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(tc.files))
			vs := cfg.TimingViolations()
			if len(vs) == 0 || vs[0].Keys != tc.want {
				t.Fatalf("violations = %v, want first on %v", vs, tc.want)
			}
			msg := vs[0].String()
			for _, want := range []string{tc.want[0], tc.want[1], "fix"} {
				if !strings.Contains(msg, want) {
					t.Errorf("violation %q lacks %q", msg, want)
				}
			}
		})
	}

	t.Run("CH-43_drain_timeout_must_stay_below_the_unit_stop_timeout", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		cfg.DrainTimeout = Duration(StopTimeout)
		if got := violationKeys(cfg); !slices.Contains(got, [2]string{"drain_timeout", "TimeoutStopSec"}) {
			t.Errorf("violations = %v, want drain_timeout against TimeoutStopSec", got)
		}
	})

	t.Run("CH-43_the_defaults_violate_nothing", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if vs := cfg.TimingViolations(); len(vs) != 0 {
			t.Errorf("violations = %v, want none", vs)
		}
	})

	t.Run("CH-43_a_zero_loop_stall_after_turns_the_watchdog_off_and_violates_nothing", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "loop_stall_after: 0s\n"}))
		if vs := cfg.TimingViolations(); len(vs) != 0 {
			t.Errorf("violations = %v, want none", vs)
		}
	})

	t.Run("CH-43_a_violation_names_its_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "stall_after: " + (time.Hour).String() + "\n"}))
		vs := cfg.TimingViolations()
		if len(vs) == 0 || !strings.Contains(vs[0].String(), "project alpha") {
			t.Errorf("violations = %v, want one naming project alpha", vs)
		}
	})
}
