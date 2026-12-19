package config

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS OB-38
func TestEventRetentionConfig(t *testing.T) {
	for _, tc := range []struct {
		name, yml string
		want      time.Duration
	}{
		{"OB-38_absent_is_the_default", "", model.DefaultEventRetention},
		{"OB-38_zero_disables_the_pass", "event_retention: 0s\n", 0},
		{"OB-38_a_bare_zero_disables_the_pass", "event_retention: \"0\"\n", 0},
		{"OB-38_a_duration_is_taken", "event_retention: 720h\n", 720 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + tc.yml}))
			if got := cfg.EventRetention.Std(); got != tc.want {
				t.Errorf("EventRetention = %s, want %s", got, tc.want)
			}
		})
	}
	t.Run("OB-38_a_change_is_live", func(t *testing.T) {
		base, _ := mustLoad(t, baseTree())
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "event_retention: 0s\n"}))
		if got := Diff(base, cfg); !slices.Contains(got, Change{Key: "event_retention", Class: ClassLive}) {
			t.Errorf("Diff = %v, want a live change of event_retention", got)
		}
	})
	for name, yml := range map[string]string{
		"negative":    "event_retention: -1h\n",
		"no_duration": "event_retention: forever\n",
	} {
		t.Run("OB-38_rejects_"+name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + yml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
		})
	}
}

// see SCENARIOS OB-40
func TestArchiveAfterConfig(t *testing.T) {
	for _, tc := range []struct {
		name, yml string
		want      time.Duration
	}{
		{"OB-40_absent_is_the_default", "", model.DefaultArchiveAfter},
		{"OB-40_zero_turns_archiving_off", "archive_after: 0s\n", 0},
		{"OB-40_a_duration_is_taken", "archive_after: 720h\n", 720 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + tc.yml}))
			if got := cfg.ArchiveAfter.Std(); got != tc.want {
				t.Errorf("ArchiveAfter = %s, want %s", got, tc.want)
			}
		})
	}
	t.Run("OB-40_a_change_is_live", func(t *testing.T) {
		base, _ := mustLoad(t, baseTree())
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "archive_after: 0s\n"}))
		if got := Diff(base, cfg); !slices.Contains(got, Change{Key: "archive_after", Class: ClassLive}) {
			t.Errorf("Diff = %v, want a live change of archive_after", got)
		}
	})
	t.Run("OB-40_rejects_a_negative_window", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "archive_after: -1h\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v, want ErrInvalid", err)
		}
	})
}
