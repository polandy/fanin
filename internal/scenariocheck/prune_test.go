package scenariocheck

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const idAA1 = "AA-1"

// see SCENARIOS SC-36: the union merge of two tightenings brings back lines whose ID now has a test; Prune drops
// them and recounts the baseline.
func TestPruneSC36(t *testing.T) {
	t.Run("SC-36_union_merged_lines_with_a_test_are_dropped_and_recounted", func(t *testing.T) {
		dir := t.TempDir()
		open := filepath.Join(dir, "open.txt")
		base := filepath.Join(dir, "baseline.json")
		write(t, open, "# header\nAA-1\tunion brought it back\nAA-2\tstill open\nAA-2\tstill open\n")
		write(t, base, "{\n  \"lint\": {\n    \"gocognit\": 9\n  },\n  \"scenario_open\": 1\n}\n")
		got, err := Prune(Options{Scenarios: scenariosFile, Dirs: []string{testsDir}, Open: open}, base)
		if err != nil {
			t.Fatalf("Prune = %v", err)
		}
		if diff := cmp.Diff([]string{idAA1, idAA2}, got); diff != "" {
			t.Errorf("dropped (-want +got):\n%s", diff)
		}
		if diff := cmp.Diff("# header\nAA-2\tstill open\n", read(t, open)); diff != "" {
			t.Errorf("open list (-want +got):\n%s", diff)
		}
		want := "{\n  \"lint\": {\n    \"gocognit\": 9\n  },\n  \"scenario_open\": 1\n}\n"
		if diff := cmp.Diff(want, read(t, base)); diff != "" {
			t.Errorf("baseline (-want +got):\n%s", diff)
		}
	})
	t.Run("SC-36_no_baseline_leaves_it_alone", func(t *testing.T) {
		open := filepath.Join(t.TempDir(), "open.txt")
		write(t, open, "AA-1\tx\n")
		if _, err := Prune(Options{Dirs: []string{testsDir}, Open: open}, ""); err != nil {
			t.Fatalf("Prune = %v", err)
		}
		if got := read(t, open); got != "" {
			t.Errorf("open list = %q, want empty", got)
		}
	})
	for name, o := range map[string]func(dir string) (Options, string){
		"SC-36_missing_open_list": func(dir string) (Options, string) {
			return Options{Dirs: []string{testsDir}, Open: filepath.Join(dir, "none.txt")}, ""
		},
		"SC-36_missing_test_dir": func(dir string) (Options, string) {
			return Options{Dirs: []string{filepath.Join(dir, "none")}, Open: filepath.Join(dir, "none.txt")}, ""
		},
		"SC-36_baseline_not_json": func(dir string) (Options, string) {
			write(t, filepath.Join(dir, "open.txt"), "AA-2\tx\n")
			write(t, filepath.Join(dir, "b.json"), "<<<<<<< ours\n")
			return Options{Dirs: []string{testsDir}, Open: filepath.Join(dir, "open.txt")}, filepath.Join(dir, "b.json")
		},
		"SC-36_baseline_missing": func(dir string) (Options, string) {
			write(t, filepath.Join(dir, "open.txt"), "AA-2\tx\n")
			return Options{Dirs: []string{testsDir}, Open: filepath.Join(dir, "open.txt")}, filepath.Join(dir, "b.json")
		},
	} {
		t.Run(name, func(t *testing.T) {
			opts, base := o(t.TempDir())
			if _, err := Prune(opts, base); !errors.Is(err, ErrInput) {
				t.Errorf("Prune = %v, want ErrInput", err)
			}
		})
	}
}

func write(t *testing.T, p, body string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
