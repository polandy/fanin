package config

import (
	"errors"
	"strings"
	"testing"
)

// see SCENARIOS AU-23
func TestReservedProjectNameAU23(t *testing.T) {
	_, err := Load(writeTree(t, with(map[string]string{"projects/global.yaml": alphaYAML})))
	if !errors.Is(err, ErrReservedProjectName) {
		t.Fatalf("Load = %v, want ErrReservedProjectName", err)
	}
	if !strings.Contains(err.Error(), "global.yaml") || !strings.Contains(err.Error(), "rename") {
		t.Errorf("error %q names neither the file nor the fix", err)
	}
}
