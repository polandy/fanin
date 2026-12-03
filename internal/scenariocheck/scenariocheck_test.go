package scenariocheck

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	scenariosFile = "testdata/scenarios.md"
	testsDir      = "testdata/tests"
	idAA2         = "AA-2"
	idZZ9         = "ZZ-9"
)

func opts(dir string) Options {
	return Options{Scenarios: scenariosFile, Dirs: []string{filepath.Join("testdata", dir)}}
}

func writeList(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "list.txt")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckCoverage(t *testing.T) {
	tests := []struct {
		name        string
		dir         string
		wantReport  []string
		wantMissing int
		wantUnknown []string
	}{
		{"missing IDs are counted per section", "tests",
			[]string{"1. Alpha: 1 of 2 covered, missing: AA-2", "2. Beta: 1 of 2 covered, missing: BB-10"}, 2, nil},
		{"all IDs covered", "full", []string{"1. Alpha: 2 of 2 covered", "2. Beta: 2 of 2 covered"}, 0, nil},
		{"an ID the file does not define", "unknown", []string{"1. Alpha: 0 of 2 covered, missing: AA-1 AA-2",
			"2. Beta: 0 of 2 covered, missing: BB-1 BB-10"}, 2, []string{idZZ9}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Check(opts(tc.dir))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tc.wantReport, res.Report()); diff != "" {
				t.Errorf("report (-want +got):\n%s", diff)
			}
			if res.MissingSections() != tc.wantMissing {
				t.Errorf("missing sections = %d, want %d", res.MissingSections(), tc.wantMissing)
			}
			if diff := cmp.Diff(tc.wantUnknown, res.Unknown); diff != "" {
				t.Errorf("unknown (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCheckExceptionsAndOpen(t *testing.T) {
	tests := []struct {
		name       string
		exceptions string
		open       string
		wantErr    string
		wantMiss   int
		wantOpen   []string
	}{
		{"an exception counts as covered", "# why\nAA-2\tretired\nBB-10\tout of repo\n", "", "", 0, nil},
		{"an open mark is accepted and listed", "", "AA-2\tno test yet\nBB-10\tneeds the runtime\n", "", 0, []string{idAA2, "BB-10"}},
		{"an exception for a tested ID", "AA-1\ttested\n", "", "AA-1", 0, nil},
		{"an open mark for a tested ID", "", "AA-1\ttested\n", "AA-1", 0, nil},
		{"an exception for an undefined ID", "ZZ-9\tnowhere\n", "", idZZ9, 0, nil},
		{"an open mark for an undefined ID", "", "ZZ-9\tnowhere\n", idZZ9, 0, nil},
		{"an open mark without a reason", "", "AA-2\n", idAA2, 0, nil},
		{"an open mark with a blank reason", "", "AA-2\t \n", idAA2, 0, nil},
		{"an ID both excepted and open", "AA-2\tretired\n", "AA-2\tlater\n", idAA2, 0, nil},
		{"a partial open list leaves the rest missing", "", "AA-2\tlater\n", "", 1, []string{idAA2}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := opts("tests")
			if tc.exceptions != "" {
				o.Exceptions = writeList(t, tc.exceptions)
			}
			if tc.open != "" {
				o.Open = writeList(t, tc.open)
			}
			res, err := Check(o)
			if tc.wantErr != "" {
				if !errors.Is(err, ErrBadMark) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want ErrBadMark naming %s", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if res.MissingSections() != tc.wantMiss {
				t.Errorf("missing sections = %d, want %d: %v", res.MissingSections(), tc.wantMiss, res.Report())
			}
			if diff := cmp.Diff(tc.wantOpen, res.Open); diff != "" {
				t.Errorf("open (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCheckInputErrors(t *testing.T) {
	tests := []struct {
		name string
		o    Options
	}{
		{"a missing scenarios file", Options{Scenarios: "testdata/nope.md", Dirs: []string{testsDir}}},
		{"a missing directory", Options{Scenarios: scenariosFile, Dirs: []string{"testdata/nope"}}},
		{"a missing exceptions file", Options{Scenarios: scenariosFile, Dirs: []string{testsDir}, Exceptions: "testdata/nope.txt"}},
		{"a file without scenario IDs", Options{Scenarios: "testdata/tests/a_test.go", Dirs: []string{testsDir}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Check(tc.o); !errors.Is(err, ErrInput) {
				t.Fatalf("err = %v, want ErrInput", err)
			}
		})
	}
}

func TestRepoScenariosAreCovered(t *testing.T) {
	res, err := Check(Options{
		Scenarios:  "../../docs/dev/scenarios",
		Dirs:       []string{"../../cmd", "../../internal", "../../pkg"},
		Exceptions: "../../scripts/scenario-exceptions.txt",
		Open:       "../../scripts/scenario-open.txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.MissingSections() != 0 || len(res.Unknown) != 0 {
		t.Errorf("repo scenarios: missing %v, unknown %v", res.Report(), res.Unknown)
	}
}

func TestCheckScenariosDirectory(t *testing.T) {
	res, err := Check(Options{Scenarios: "testdata/split", Dirs: []string{testsDir}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1. Alpha: 0 of 1 covered, missing: AA-1", "2. Beta: 0 of 1 covered, missing: BB-1"}
	if diff := cmp.Diff(want, res.Report()); diff != "" {
		t.Errorf("report mismatch (-want +got):\n%s", diff)
	}
}

func TestCheckDuplicateIDAcrossFiles(t *testing.T) {
	_, err := Check(Options{Scenarios: "testdata/dupsplit", Dirs: []string{testsDir}})
	if !errors.Is(err, ErrInput) {
		t.Fatalf("err = %v, want ErrInput", err)
	}
	if !strings.Contains(err.Error(), "AA-1") {
		t.Errorf("err = %v, want it to name AA-1", err)
	}
}
