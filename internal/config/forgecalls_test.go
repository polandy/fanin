package config

import (
	"errors"
	"testing"
	"time"
)

func TestForgeCallsConfig(t *testing.T) {
	t.Run("GH-98_defaults", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		want := ForgeCalls{MaxConcurrent: DefaultForgeMaxConcurrent, MinSpacing: Duration(DefaultForgeMinSpacing),
			SecondaryRetries: DefaultForgeSecondaryRetries, PRViewTTL: Duration(DefaultForgePRViewTTL)}
		if cfg.ForgeCalls != want {
			t.Errorf("forge_calls = %+v, want %+v", cfg.ForgeCalls, want)
		}
	})
	t.Run("GH-98_keys_are_read", func(t *testing.T) {
		yml := "forge_calls:\n  max_concurrent: 2\n  min_spacing: 1s\n  secondary_retries: 5\n  pr_view_ttl: 30s\n"
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + yml}))
		want := ForgeCalls{MaxConcurrent: 2, MinSpacing: Duration(time.Second), SecondaryRetries: 5,
			PRViewTTL: Duration(30 * time.Second)}
		if cfg.ForgeCalls != want {
			t.Errorf("forge_calls = %+v, want %+v", cfg.ForgeCalls, want)
		}
	})
	for name, yml := range map[string]string{
		"zero_concurrent":   "forge_calls:\n  max_concurrent: 0\n",
		"negative_retries":  "forge_calls:\n  secondary_retries: -1\n",
		"bad_spacing":       "forge_calls:\n  min_spacing: fast\n",
		"forge_calls_extra": "forge_calls:\n  per_hour: 3\n",
	} {
		t.Run("GH-98_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}
