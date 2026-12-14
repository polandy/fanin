package config

import (
	"strings"
	"testing"
)

// see SCENARIOS CH-54
func TestReturnSlots(t *testing.T) {
	t.Run("CH-54_return_slots_defaults_to_zero", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").ReturnSlots; got != 0 {
			t.Errorf("ReturnSlots = %d, want 0", got)
		}
	})
	t.Run("CH-54_return_slots_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "return_slots: 2\n"}))
		if got := mustProject(t, cfg, "alpha").ReturnSlots; got != 2 {
			t.Errorf("ReturnSlots = %d, want 2", got)
		}
	})
	t.Run("CH-54_return_slots_below_zero_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "return_slots: -1\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "/return_slots") || !strings.Contains(err.Error(), "minimum") {
			t.Errorf("Load = %v, want a minimum error naming /return_slots", err)
		}
	})
}
