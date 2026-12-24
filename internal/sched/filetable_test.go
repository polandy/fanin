package sched

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const fileTablePath = "docs/dev/spec/sched-files.md"

var fileTableRow = regexp.MustCompile("^\\| `([^`]+)` \\|")

// fileTableGaps returns one message per difference between the rows of table and files.
func fileTableGaps(table string, files []string) []string {
	var gaps, named []string
	rows, grouped := map[string]int{}, false
	for _, line := range strings.Split(table, "\n") {
		if strings.HasPrefix(line, "## ") {
			grouped = true
			continue
		}
		m := fileTableRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		name := m[1]
		if rows[name]++; rows[name] == 1 {
			named = append(named, name)
		} else if rows[name] == 2 {
			gaps = append(gaps, name+" has more than one row")
		}
		if !grouped {
			gaps = append(gaps, name+" stands under no group heading")
		}
	}
	for _, f := range files {
		if rows[f] == 0 {
			gaps = append(gaps, fmt.Sprintf("%s has no row in %s: add it to its group", f, fileTablePath))
		}
	}
	for _, name := range named {
		if !slices.Contains(files, name) {
			gaps = append(gaps, fmt.Sprintf("%s names %s, which does not exist: remove the row", fileTablePath, name))
		}
	}
	return gaps
}

// TestQL46FileTableGaps: see SCENARIOS QL-46.
func TestQL46FileTableGaps(t *testing.T) {
	const head = "## Group\n\n| File | Purpose | Main test |\n| --- | --- | --- |\n"
	const a, b = "| `a.go` | A. | - |\n", "| `b.go` | B. | - |\n"
	files := []string{"a.go", "b.go"}
	for _, tc := range []struct {
		name  string
		table string
		want  []string
	}{
		{"complete table", head + a + b, nil},
		{"missing row", head + a,
			[]string{"b.go has no row in docs/dev/spec/sched-files.md: add it to its group"}},
		{"stale row", head + a + b + "| `gone.go` | Gone. | - |\n",
			[]string{"docs/dev/spec/sched-files.md names gone.go, which does not exist: remove the row"}},
		{"double row", head + a + b + a, []string{"a.go has more than one row"}},
		{"row above the first heading", a + head + b, []string{"a.go stands under no group heading"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, fileTableGaps(tc.table, files)); diff != "" {
				t.Errorf("gaps mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestQL46FileTableIsComplete: see SCENARIOS QL-46.
func TestQL46FileTableIsComplete(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, e := range entries {
		if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			files = append(files, n)
		}
	}
	if len(files) == 0 {
		t.Fatal("no production file found in the package directory")
	}
	table, err := os.ReadFile("../../" + fileTablePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, gap := range fileTableGaps(string(table), files) {
		t.Error(gap)
	}
}
