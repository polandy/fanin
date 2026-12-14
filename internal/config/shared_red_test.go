package config

import (
	"strings"
	"testing"
)

func TestSharedRedMinPRs(t *testing.T) {
	t.Run("FX-3_shared_red_min_prs_defaults_to_two", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").SharedRedMinPRs; got != 2 {
			t.Errorf("SharedRedMinPRs = %d, want 2", got)
		}
	})
	t.Run("FX-3_shared_red_min_prs_zero_turns_it_off", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "shared_red_min_prs: 0\n"}))
		if got := mustProject(t, cfg, "alpha").SharedRedMinPRs; got != 0 {
			t.Errorf("SharedRedMinPRs = %d, want 0", got)
		}
	})
	t.Run("FX-3_shared_red_min_prs_below_zero_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "shared_red_min_prs: -1\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "/shared_red_min_prs") || !strings.Contains(err.Error(), "minimum") {
			t.Errorf("Load = %v, want a minimum error naming /shared_red_min_prs", err)
		}
	})
}
