package scenariocheck

import (
	"strings"
	"testing"
)

// TestQL57LineLengthEnabled: see SCENARIOS QL-57.
func TestQL57LineLengthEnabled(t *testing.T) {
	cfg := ratchetFile(t, ".golangci.yml")
	if !strings.Contains(cfg, "    - lll\n") {
		t.Errorf(".golangci.yml does not enable lll; add it under linters.enable")
	}
	if !strings.Contains(cfg, "line-length: 120") {
		t.Errorf(".golangci.yml lacks \"line-length: 120\" under linters.settings.lll")
	}
}
