package config

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

func boundOf(b model.Bound) [2]float64 {
	var out [2]float64
	if b.Min != nil {
		out[0] = *b.Min
	}
	if b.Max != nil {
		out[1] = *b.Max
	}
	return out
}

func TestStatsConfig(t *testing.T) {
	t.Run("SF-27_unset_keeps_the_defaults", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if diff := cmp.Diff(model.DefaultTargets(), cfg.StatsTargets()); diff != "" {
			t.Errorf("targets (-want +got):\n%s", diff)
		}
	})

	t.Run("SF-27_overrides_replace_one_target_each", func(t *testing.T) {
		yml := faninYAML + "stats:\n  targets:\n    cycle_time_p50: {max: 30m}\n    zero_touch_ratio: {min: 0.5}\n" +
			"    slot_utilisation: {min: 0.4, max: 0.9}\n  regression: {relative: 0.1, min_sample: 5}\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: yml}))
		got := cfg.StatsTargets()
		if v := boundOf(got.Bounds[model.MeasureCycleP50]); v != [2]float64{0, (30 * time.Minute).Seconds()} {
			t.Errorf("cycle p50 = %v", v)
		}
		if v := boundOf(got.Bounds[model.MeasureZeroTouch]); v != [2]float64{0.5, 0} {
			t.Errorf("zero touch = %v", v)
		}
		if v := boundOf(got.Bounds[model.MeasureSlotUtilisation]); v != [2]float64{0.4, 0.9} {
			t.Errorf("slots = %v", v)
		}
		if v := boundOf(got.Bounds[model.MeasureCycleP85]); v != [2]float64{0, (2 * time.Hour).Seconds()} {
			t.Errorf("cycle p85 = %v, want the default", v)
		}
		if got.Regression != (model.Regression{Relative: 0.1, MinSample: 5}) {
			t.Errorf("regression = %+v", got.Regression)
		}
	})

	t.Run("SF-99_a_configured_touch_free_bound_overrides_the_default", func(t *testing.T) {
		yml := faninYAML + "stats:\n  targets:\n    touch_free_ratio: {min: 0.7}\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: yml}))
		if v := boundOf(cfg.StatsTargets().Bounds[model.MeasureTouchFree]); v != [2]float64{0.7, 0} {
			t.Errorf("touch free = %v", v)
		}
	})

	t.Run("SF-99_rejects_a_touch_free_min_above_its_max", func(t *testing.T) {
		yml := faninYAML + "stats:\n  targets:\n    touch_free_ratio: {min: 0.9, max: 0.5}\n"
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: yml})))
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "above the max") {
			t.Fatalf("Load = %v, want ErrInvalid for min above max", err)
		}
	})

	t.Run("SF-49_the_sonnet_candidate_threshold_defaults_and_overrides", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if got := cfg.StatsTargets().SonnetMaxDiffLines; got != model.DefaultSonnetMaxDiffLines {
			t.Errorf("default threshold = %d; want %d", got, model.DefaultSonnetMaxDiffLines)
		}
		cfg, _ = mustLoad(t, with(map[string]string{fileFanin: faninYAML + "stats:\n  sonnet_candidate: {max_diff_lines: 250}\n"}))
		if got := cfg.StatsTargets().SonnetMaxDiffLines; got != 250 {
			t.Errorf("threshold = %d; want 250", got)
		}
	})

	for name, yml := range map[string]string{
		"negative_diff_lines": "stats:\n  sonnet_candidate: {max_diff_lines: -1}\n",
		"unknown_measure":     "stats:\n  targets:\n    colour: {max: 1}\n",
		"unknown_bound":       "stats:\n  targets:\n    cycle_time_p50: {top: 1}\n",
		"bad_duration":        "stats:\n  targets:\n    cycle_time_p50: {max: soon}\n",
		"min_above_max":       "stats:\n  targets:\n    slot_utilisation: {min: 0.9, max: 0.5}\n",
		"negative_sample":     "stats:\n  regression: {min_sample: -1}\n",
		"negative_percent":    "stats:\n  regression: {relative: -0.1}\n",
	} {
		t.Run("SF-27_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}
