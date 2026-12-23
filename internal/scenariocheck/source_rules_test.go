package scenariocheck

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestQL42ListedTestsExist: see SCENARIOS QL-42.
func TestQL42ListedTestsExist(t *testing.T) {
	const list = "scripts/source-rules.txt"
	for i, line := range strings.Split(ratchetFile(t, list), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) < 2 {
			t.Errorf("%s:%d: %q names no test; write \"<package> <TestName> [integration]\"", list, i+1, line)
			continue
		}
		pkg, name := fields[0], fields[1]
		files, err := filepath.Glob(filepath.Join(ratchetRoot, pkg, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, f := range files {
			rel, err := filepath.Rel(ratchetRoot, f)
			if err != nil {
				t.Fatal(err)
			}
			found = found || strings.Contains(ratchetFile(t, rel), "\nfunc "+name+"(")
		}
		if !found {
			t.Errorf("%s:%d: package %s has no test %s; fix the line or restore the test", list, i+1, pkg, name)
		}
	}
}
