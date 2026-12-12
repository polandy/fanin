package config

import (
	"errors"
	"testing"
	"time"
)

func TestAPIStreamConfig(t *testing.T) {
	t.Run("AC-10_defaults_are_32_streams_and_30s", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.API.MaxStreams != 32 || cfg.API.StreamWriteTimeout.Std() != 30*time.Second {
			t.Errorf("api = %+v, want 32 streams and 30s", cfg.API)
		}
	})
	t.Run("AC-11_keys_are_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "api:\n  max_streams: 4\n  stream_write_timeout: 10s\n"}))
		if cfg.API.MaxStreams != 4 || cfg.API.StreamWriteTimeout.Std() != 10*time.Second {
			t.Errorf("api = %+v, want 4 streams and 10s", cfg.API)
		}
	})
	t.Run("AC-22_live_viewers_default_3_and_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.API.LiveViewers != 3 {
			t.Errorf("live_viewers = %d, want 3", cfg.API.LiveViewers)
		}
		cfg, _ = mustLoad(t, with(map[string]string{fileFanin: faninYAML + "api:\n  live_viewers: 1\n"}))
		if cfg.API.LiveViewers != 1 {
			t.Errorf("live_viewers = %d, want 1", cfg.API.LiveViewers)
		}
	})
	for name, yml := range map[string]string{
		"zero_live_viewers": "api:\n  live_viewers: 0\n",
		"zero_streams":      "api:\n  max_streams: 0\n",
		"stray_api_key":     "api:\n  streams: 5\n",
		"text_timeout":      "api:\n  stream_write_timeout: soon\n",
	} {
		t.Run("AC-10_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}
