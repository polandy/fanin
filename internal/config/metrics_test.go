package config

import (
	"errors"
	"slices"
	"testing"
)

func TestMetricsConfig(t *testing.T) {
	t.Run("OB-21_prometheus_is_off_by_default", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.Metrics.Prometheus.Enabled {
			t.Error("metrics.prometheus.enabled = true without the key, want false")
		}
	})

	t.Run("OB-21_enabled_turns_it_on_and_is_live", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "metrics:\n  prometheus:\n    enabled: true\n"}))
		if !cfg.Metrics.Prometheus.Enabled {
			t.Error("metrics.prometheus.enabled = false, want true")
		}
		base, _ := mustLoad(t, baseTree())
		got := Diff(base, cfg)
		if !slices.Contains(got, Change{Key: "metrics", Class: ClassLive}) {
			t.Errorf("Diff = %v, want a live change of metrics", got)
		}
	})

	for name, yml := range map[string]string{
		"unknown_key_in_metrics": "metrics:\n  prometheus:\n    token_file: x\n",
		"unknown_block":          "metrics:\n  statsd: {}\n",
		"not_a_bool":             "metrics:\n  prometheus:\n    enabled: sometimes\n",
	} {
		t.Run("OB-21_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}
