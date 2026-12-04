package config

import (
	"strings"
	"testing"
)

// see SCENARIOS CH-12
func TestWarnings(t *testing.T) {
	t.Run("CH-12_max_active_prs_not_above_max_parallel_warns", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs: 2\n"}))
		got := strings.Join(cfg.Warnings(), "\n")
		if !strings.Contains(got, "project alpha: max_active_prs (2) is not greater than max_parallel (2)") {
			t.Errorf("warnings = %q, want one for alpha", got)
		}
	})

	t.Run("CH-12_max_active_prs_above_max_parallel_does_not_warn", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs: 3\n"}))
		for _, w := range cfg.Warnings() {
			if strings.Contains(w, "project alpha") {
				t.Errorf("warning %q for alpha, want none with max_active_prs 3 above max_parallel 2", w)
			}
		}
	})
}
