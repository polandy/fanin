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

// see SCENARIOS CH-60
func TestSerialParallel(t *testing.T) {
	t.Run("CH-60_serial_parallel_defaults_to_off", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if got := mustProject(t, cfg, "alpha").SerialParallel; got != SerialParallelOff {
			t.Errorf("SerialParallel = %q, want %q", got, SerialParallelOff)
		}
	})
	t.Run("CH-60_serial_parallel_disjoint_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "serial: true\nserial_parallel: disjoint\n"}))
		if got := mustProject(t, cfg, "alpha").SerialParallel; got != SerialParallelDisjoint {
			t.Errorf("SerialParallel = %q, want %q", got, SerialParallelDisjoint)
		}
	})
	t.Run("CH-60_an_unknown_serial_parallel_is_refused", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "serial_parallel: always\n"}))
		_, err := Load(dir)
		if err == nil || !strings.Contains(err.Error(), "serial_parallel") {
			t.Errorf("Load = %v, want an error naming serial_parallel", err)
		}
	})
	t.Run("CH-60_serial_parallel_is_live", func(t *testing.T) {
		if got := projectClasses["serial_parallel"]; got != ClassLive {
			t.Errorf("class of serial_parallel = %v, want %v", got, ClassLive)
		}
	})
}
