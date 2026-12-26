package config

import (
	"errors"
	"strings"
	"testing"
)

// see SCENARIOS LR-24: operator.fix_project is off unless set and must name a configured project.
func TestLR21Operator(t *testing.T) {
	t.Run("LR-24_unset_is_off", func(t *testing.T) {
		cfg, _ := mustLoad(t, baseTree())
		if cfg.Operator.FixProject != "" {
			t.Errorf("Operator.FixProject = %q, want empty", cfg.Operator.FixProject)
		}
	})
	t.Run("LR-24_known_project_is_read", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileFanin: faninYAML + "operator:\n  fix_project: " + projAlpha + "\n"}))
		if cfg.Operator.FixProject != projAlpha {
			t.Errorf("Operator.FixProject = %q, want alpha", cfg.Operator.FixProject)
		}
	})
	t.Run("LR-24_unknown_project_is_an_error", func(t *testing.T) {
		_, err := Load(writeTree(t, with(map[string]string{fileFanin: faninYAML + "operator:\n  fix_project: " + rhGamma + "\n"})))
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("Load = %v, want ErrInvalid", err)
		}
		for _, w := range []string{fileFanin, "/operator/fix_project", rhGamma, ruleProjectKnown} {
			if !strings.Contains(err.Error(), w) {
				t.Errorf("error %q lacks %q", err, w)
			}
		}
	})
}
