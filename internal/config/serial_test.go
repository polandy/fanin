package config

import (
	"errors"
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

// ptrMaxParallel is where a refused max_parallel is reported.
const ptrMaxParallel = "/max_parallel"

// see SCENARIOS CH-94: serial_parallel optimistic needs serial and at least two slots.
func TestSerialOptimistic(t *testing.T) {
	const optimisticYAML = alphaYAML + "serial: true\nserial_parallel: optimistic\n"
	t.Run("CH-94_optimistic_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: optimisticYAML}))
		if got := mustProject(t, cfg, "alpha").SerialParallel; got != SerialParallelOptimistic {
			t.Errorf("SerialParallel = %q, want %q", got, SerialParallelOptimistic)
		}
	})
	for _, c := range []struct {
		name, yaml string
		want       []string
	}{
		{"CH-94_optimistic_without_serial_is_refused", strings.Replace(optimisticYAML, "serial: true\n", "", 1),
			[]string{"/serial_parallel", SerialParallelOptimistic, "set serial: true"}},
		{"CH-94_optimistic_with_one_slot_is_refused", strings.Replace(optimisticYAML, "max_parallel: 2", "max_parallel: 1", 1),
			[]string{ptrMaxParallel, "1", "set max_parallel: 2 or more"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(writeTree(t, with(map[string]string{fileAlpha: c.yaml})))
			if !errors.Is(err, ErrInvalid) {
				t.Fatalf("Load = %v, want ErrInvalid", err)
			}
			for _, w := range append(c.want, "rule "+ruleOptimistic) {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}
