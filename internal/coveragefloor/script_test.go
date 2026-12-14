//go:build integration

package coveragefloor

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const profile = `mode: atomic
example.com/m/internal/gate/a.go:1.1,2.2 8 1
example.com/m/internal/gate/a.go:3.1,4.2 2 0
example.com/m/internal/sched/b.go:1.1,2.2 10 1
`

// run executes the check script against a fixture profile and floor file and returns its exit code and output.
func run(t *testing.T, floors string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	prof := filepath.Join(dir, "cover.out")
	fl := filepath.Join(dir, "coverage.txt")
	if err := os.WriteFile(prof, []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fl, []byte(floors), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := exec.Command("bash", "scripts/check-coverage.sh", prof, fl)
	cmd.Dir = "../.."
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if err == nil {
		return 0, out.String()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), out.String()
	}
	t.Fatal(err)
	return -1, ""
}

type scriptCase struct {
	name   string
	floors string
	code   int
	want   []string
	absent []string
}

func runCases(t *testing.T, id string, tests []scriptCase) {
	t.Helper()
	for _, tc := range tests {
		t.Run(id+"_"+tc.name, func(t *testing.T) {
			code, out := run(t, tc.floors)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; output:\n%s", code, tc.code, out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(out, a) {
					t.Errorf("output has %q:\n%s", a, out)
				}
			}
		})
	}
}

func TestFloorFails(t *testing.T) {
	t.Run("QL-17_below_floor", func(t *testing.T) {
		runCases(t, "x", []scriptCase{
			{"at_floor_passes", "internal/gate 80.0\n", 0, []string{"internal/gate 80.0%"}, []string{"raise"}},
			{"below_floor_fails", "internal/gate 80.1\n", 1, []string{"internal/gate", "below its floor 80.1%"}, nil},
			{"one_failing_package_fails_all", "internal/gate 80.0\ninternal/sched 100.1\n", 1, []string{"internal/sched"}, nil},
			{"malformed_floor_line_is_an_error", "internal/gate eighty\n", 2, []string{"eighty"}, nil},
			{"comments_and_blank_lines_are_skipped", "# floors\n\ninternal/gate 80.0\n", 0, nil, nil},
		})
	})
}

func TestMissingPackageLine(t *testing.T) {
	t.Run("QL-18_missing_package_line_fails", func(t *testing.T) {
		runCases(t, "x", []scriptCase{
			{"no_statements", "internal/store 50.0\n", 1, []string{"internal/store", "no statements"}, nil},
		})
	})
}

func TestRaiseHint(t *testing.T) {
	t.Run("QL-19_well_above_prints_hint", func(t *testing.T) {
		runCases(t, "x", []scriptCase{
			{"two_above", "internal/gate 70.0\n", 0, []string{"raise the floor", "internal/gate"}, nil},
			{"exactly_one_above_no_hint", "internal/gate 79.0\n", 0, nil, []string{"raise"}},
		})
	})
}

func TestCoverageFloorFile(t *testing.T) {
	b, err := os.ReadFile("../../quality/coverage.txt")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && !strings.HasPrefix(l, "#") {
			seen[f[0]] = true
		}
	}
	for _, p := range []string{"gate", "sched", "store", "hook", "permission", "report", "owner", "review", "watchdog"} {
		t.Run("QL-20_"+p, func(t *testing.T) {
			if !seen["internal/"+p] {
				t.Errorf("quality/coverage.txt has no floor for internal/%s; add a line with its measured percent", p)
			}
		})
	}
}
