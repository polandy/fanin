package config

import (
	"errors"
	"strings"
	"testing"
)

// see SCENARIOS PK-13
func TestMaxActivePRsDisjoint(t *testing.T) {
	t.Run("PK-13_unset_reads_as_max_active_prs", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs: 2\n"}))
		if got := mustProject(t, cfg, "alpha").MaxActivePRsDisjoint; got != 2 {
			t.Errorf("MaxActivePRsDisjoint = %d, want 2 (max_active_prs)", got)
		}
	})
	t.Run("PK-13_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs_disjoint: 3\n"}))
		if got := mustProject(t, cfg, "alpha").MaxActivePRsDisjoint; got != 3 {
			t.Errorf("MaxActivePRsDisjoint = %d, want 3", got)
		}
	})
	t.Run("PK-13_below_max_active_prs_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs: 3\nmax_active_prs_disjoint: 2\n"}))
		_, err := Load(dir)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "/max_active_prs_disjoint") ||
			!strings.Contains(err.Error(), "max_active_prs (3)") {
			t.Errorf("Load = %v, want ErrInvalid naming /max_active_prs_disjoint and max_active_prs (3)", err)
		}
	})
	t.Run("PK-13_below_one_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "max_active_prs_disjoint: 0\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "/max_active_prs_disjoint") || !strings.Contains(err.Error(), "minimum") {
			t.Errorf("Load = %v, want a minimum error naming /max_active_prs_disjoint", err)
		}
	})
}
