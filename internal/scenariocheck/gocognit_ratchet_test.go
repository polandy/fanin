package scenariocheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	gocognitLimit = "min-complexity: 20"
	gocognitKey   = "gocognit"
)

func ratchetFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ratchetRoot, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestQL34GocognitEnabledWithLimit: see SCENARIOS QL-34.
func TestQL34GocognitEnabledWithLimit(t *testing.T) {
	cfg := ratchetFile(t, ".golangci.yml")
	if !strings.Contains(cfg, "    - "+gocognitKey+"\n") {
		t.Errorf(".golangci.yml does not enable %s; add it under linters.enable", gocognitKey)
	}
	if !strings.Contains(cfg, gocognitLimit) {
		t.Errorf(".golangci.yml lacks %q under linters.settings.%s", gocognitLimit, gocognitKey)
	}
}

// TestQL34BaselineHoldsGocognitCount: see SCENARIOS QL-34.
func TestQL34BaselineHoldsGocognitCount(t *testing.T) {
	var base struct {
		Lint map[string]int `json:"lint"`
	}
	if err := json.Unmarshal([]byte(ratchetFile(t, "quality/baseline.json")), &base); err != nil {
		t.Fatal(err)
	}
	if n, ok := base.Lint[gocognitKey]; !ok || n <= 0 {
		t.Errorf("quality/baseline.json lint.%s = %d (present %v); run scripts/ratchet-measure.sh and record the count", gocognitKey, n, ok)
	}
}

// TestQL34NoNolintGocognit: see SCENARIOS QL-34.
func TestQL34NoNolintGocognit(t *testing.T) {
	err := filepath.WalkDir(filepath.Join(ratchetRoot, "internal"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "gocognit_ratchet_test.go") {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		if strings.Contains(string(b), "nolint:"+gocognitKey) {
			t.Errorf("%s suppresses %s with a nolint directive; lower the complexity or keep it in the baseline", p, gocognitKey)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestQL32MeasureCountsWholeTree: see SCENARIOS QL-32 and QL-33.
func TestQL32MeasureCountsWholeTree(t *testing.T) {
	m := ratchetFile(t, "scripts/ratchet-measure.sh")
	for _, want := range []string{"--enable=" + gocognitKey, "--new-from-merge-base=", "--max-issues-per-linter=0"} {
		if !strings.Contains(m, want) {
			t.Errorf("scripts/ratchet-measure.sh lacks %q; the %s count must cover the whole tree", want, gocognitKey)
		}
	}
}

// TestQL33CheckRatchetAsksToLowerBaseline: see SCENARIOS QL-33.
func TestQL33CheckRatchetAsksToLowerBaseline(t *testing.T) {
	if s := ratchetFile(t, "scripts/check-ratchet.sh"); !strings.Contains(s, "it got better; lower") {
		t.Error("scripts/check-ratchet.sh no longer asks to lower the baseline when a count falls; restore the message")
	}
}
