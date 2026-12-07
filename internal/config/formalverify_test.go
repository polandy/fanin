package config

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// TestLoadFormalVerifyFV1 covers SCENARIOS FV-1: formal_verify is a project key whose timeout defaults to 20m
// whether the block is absent, empty or set.
func TestLoadFormalVerifyFV1(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       FormalVerify
	}{
		{"absent", "", FormalVerify{Timeout: Duration(20 * time.Minute)}},
		{"empty", "formal_verify: {}\n", FormalVerify{Timeout: Duration(20 * time.Minute)}},
		{"set", "formal_verify:\n  timeout: 5m\n", FormalVerify{Timeout: Duration(5 * time.Minute)}},
	} {
		t.Run("FV-1_"+tc.name, func(t *testing.T) {
			cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + tc.yaml}))
			if diff := cmp.Diff(tc.want, cfg.Projects[0].FormalVerify); diff != "" {
				t.Errorf("formal_verify (-want +got):\n%s", diff)
			}
		})
	}
}

// TestLoadFormalVerifyRefusedFV2 covers SCENARIOS FV-2: an unknown key, a bad timeout or the block under
// defaults is a config error naming its pointer; config effective prints the defaults.
func TestLoadFormalVerifyRefusedFV2(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
		want       []string
	}{
		{"unknown_formal_key", "formal_verify:\n  " + unknownKey + ": blue\n", []string{"/formal_verify", unknownKey}},
		{"bad_timeout", "formal_verify:\n  timeout: soonish\n", []string{"/formal_verify/timeout", "soonish"}},
		{"zero_timeout", "formal_verify:\n  timeout: 0s\n", []string{"/formal_verify/timeout"}},
		{"not_a_default", "", []string{ptrDefaults}},
	} {
		t.Run("FV-2_"+tc.name, func(t *testing.T) {
			files := with(map[string]string{fileAlpha: alphaYAML + tc.yaml})
			if tc.name == "not_a_default" {
				files = with(map[string]string{fileFanin: faninYAML + "  formal_verify:\n    timeout: 5m\n"})
			}
			_, err := Load(writeTree(t, files))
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
	t.Run("FV-2_effective_prints_defaults", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		eff, err := cfg.Effective("alpha", fakeSecrets{})
		if err != nil {
			t.Fatalf("Effective: %v", err)
		}
		var buf bytes.Buffer
		if err := eff.WriteYAML(&buf); err != nil {
			t.Fatalf("WriteYAML: %v", err)
		}
		for _, s := range []string{"formal_verify:", "timeout: 20m"} {
			if !strings.Contains(buf.String(), s) {
				t.Errorf("dump lacks %q:\n%s", s, buf.String())
			}
		}
	})
}
