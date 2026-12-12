package scenariocheck

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const ratchetRoot = "../.."

var (
	ratchetTestField = regexp.MustCompile(`(?s)Test: (.*?)\.\s+Mark:`)
	ratchetBashTest  = regexp.MustCompile("`[A-Za-z0-9_-]+\\.sh(#[^`]*)?`")
)

// ratchetOpenCount counts the entries of scripts/scenario-open.txt (lines that are neither comment nor blank).
func ratchetOpenCount(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ratchetRoot, "scripts/scenario-open.txt"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if s := strings.TrimSpace(l); s != "" && !strings.HasPrefix(s, "#") {
			n++
		}
	}
	return n
}

// TestQL23BaselineHoldsOpenCount: see SCENARIOS QL-23.
func TestQL23BaselineHoldsOpenCount(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(ratchetRoot, "quality/baseline.json"))
	if err != nil {
		t.Fatal(err)
	}
	var base map[string]json.RawMessage
	if err := json.Unmarshal(b, &base); err != nil {
		t.Fatal(err)
	}
	raw, ok := base["scenario_open"]
	if !ok {
		t.Fatal("quality/baseline.json has no scenario_open; add the count of scripts/scenario-open.txt")
	}
	var got int
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("scenario_open is not a number: %v", err)
	}
	if want := ratchetOpenCount(t); got != want {
		t.Errorf("scenario_open = %d, scripts/scenario-open.txt holds %d; make them equal", got, want)
	}
}

// TestQL23MeasureReportsOpenCount: see SCENARIOS QL-23.
func TestQL23MeasureReportsOpenCount(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(ratchetRoot, "scripts/ratchet-measure.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "scenario_open") || !strings.Contains(string(b), "scenario-open.txt") {
		t.Error("scripts/ratchet-measure.sh does not measure scenario_open from scripts/scenario-open.txt")
	}
}

// TestQL24NoBashTestInTestFields: see SCENARIOS QL-24.
func TestQL24NoBashTestInTestFields(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(ratchetRoot, "docs/dev/scenarios/*.md"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenario files: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ratchetTestField.FindAllStringSubmatch(string(b), -1) {
			if bad := ratchetBashTest.FindString(m[1]); bad != "" {
				t.Errorf("%s: Test field cites %s of the retired bash orchestrator; name the fanin test or use —", filepath.Base(f), bad)
			}
		}
	}
}

// TestQL24DetectsBashTest: see SCENARIOS QL-24.
func TestQL24DetectsBashTest(t *testing.T) {
	m := ratchetTestField.FindStringSubmatch("- Source: x. Test: `loop.sh#21`. Mark: PARITY.")
	if m == nil || !ratchetBashTest.MatchString(m[1]) {
		t.Error("the bash-test pattern misses `loop.sh#21`")
	}
	m = ratchetTestField.FindStringSubmatch("- Source: x. Test: `scripts/test-checks.sh`. Mark: CHANGES.")
	if m == nil || ratchetBashTest.MatchString(m[1]) {
		t.Error("the bash-test pattern flags a fanin script test")
	}
}
