package config

import (
	"strings"
	"testing"
)

// see SCENARIOS CH-58
func TestSerial(t *testing.T) {
	t.Run("CH-58_serial_defaults_to_off", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if mustProject(t, cfg, "alpha").Serial {
			t.Error("Serial = true, want false by default")
		}
	})
	t.Run("CH-58_serial_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "serial: true\n"}))
		if !mustProject(t, cfg, "alpha").Serial {
			t.Error("Serial = false, want true")
		}
	})
	t.Run("CH-58_a_non_boolean_serial_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "serial: once\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "serial") {
			t.Errorf("Load = %v, want an error naming serial", err)
		}
	})
}
