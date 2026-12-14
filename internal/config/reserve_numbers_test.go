package config

import (
	"strings"
	"testing"
)

func TestReserveNumbers(t *testing.T) {
	t.Run("CH-48_reserve_numbers_is_off_by_default", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(nil))
		if mustProject(t, cfg, "alpha").ReserveNumbers {
			t.Error("ReserveNumbers = true, want false by default")
		}
	})
	t.Run("CH-48_reserve_numbers_is_read_from_the_project", func(t *testing.T) {
		cfg, _ := mustLoad(t, with(map[string]string{fileAlpha: alphaYAML + "reserve_numbers: true\n"}))
		if !mustProject(t, cfg, "alpha").ReserveNumbers {
			t.Error("ReserveNumbers = false, want true as set")
		}
	})
	t.Run("CH-48_reserve_numbers_must_be_a_boolean", func(t *testing.T) {
		dir := writeTree(t, with(map[string]string{fileAlpha: alphaYAML + "reserve_numbers: maybe\n"}))
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "reserve_numbers") {
			t.Errorf("Load = %v, want an error naming reserve_numbers", err)
		}
	})
	t.Run("CH-48_reserve_numbers_is_live", func(t *testing.T) {
		if got := projectClasses["reserve_numbers"]; got != ClassLive {
			t.Errorf("class = %v, want %v", got, ClassLive)
		}
	})
}
