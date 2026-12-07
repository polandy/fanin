package config

import (
	"errors"
	"testing"
	"time"
)

func TestEventRateConfig(t *testing.T) {
	t.Run("OB-25_defaults_are_1000_per_10m", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.EventRate.MaxPerType != DefaultEventRateMax || cfg.EventRate.Window.Std() != 10*time.Minute {
			t.Errorf("event_rate = %+v, want 1000 per 10m", cfg.EventRate)
		}
	})
	t.Run("OB-25_keys_are_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "event_rate:\n  max_per_type: 50\n  window: 1h\n"}))
		if cfg.EventRate.MaxPerType != 50 || cfg.EventRate.Window.Std() != time.Hour {
			t.Errorf("event_rate = %+v, want 50 per 1h", cfg.EventRate)
		}
	})
	for name, yml := range map[string]string{
		"zero_max":     "event_rate:\n  max_per_type: 0\n",
		"negative_max": "event_rate:\n  max_per_type: -5\n",
		"bad_window":   "event_rate:\n  window: soon\n",
		"other_key":    "event_rate:\n  per_second: 3\n",
	} {
		t.Run("OB-25_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}
