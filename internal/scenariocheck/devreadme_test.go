package scenariocheck

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var readmeBacktick = regexp.MustCompile("`([^`\n]+)`")

var readmeRoots = []string{"cmd/", "internal/", "pkg/", "scripts/", "config/", "docs/"}

// readmeGaps returns one message per spec without a link, folder without its path and named path that does not exist.
func readmeGaps(readme string, specs, dirs []string, exists func(string) bool) []string {
	var gaps []string
	for _, s := range specs {
		if !strings.Contains(readme, "](spec/"+s+")") && !strings.Contains(readme, "](spec/"+s+"#") {
			gaps = append(gaps, "no link to spec/"+s+"; add its line under Specs")
		}
	}
	for _, d := range dirs {
		if !strings.Contains(readme, "`"+d+"`") {
			gaps = append(gaps, "no line for the folder "+d+"; add it to the Code map")
		}
	}
	for _, m := range readmeBacktick.FindAllStringSubmatch(readme, -1) {
		p := m[1]
		rooted := slices.ContainsFunc(readmeRoots, func(r string) bool { return strings.HasPrefix(p, r) })
		placeholder := strings.ContainsAny(p, "<*") || strings.Contains(p, "NNNN")
		if rooted && !placeholder && !exists(p) {
			gaps = append(gaps, "the path "+p+" does not exist; correct or remove it")
		}
	}
	return gaps
}

// TestQL47ReadmeGaps: see SCENARIOS QL-47.
func TestQL47ReadmeGaps(t *testing.T) {
	const complete = "- [a](spec/a.md)\n- [b](spec/b.md#part)\n- `internal/x`: x\n- `cmd/y`: y\n"
	specs := []string{"a.md", "b.md"}
	dirs := []string{"cmd/y", "internal/x"}
	present := []string{"cmd/y", "internal/x"}
	tests := []struct {
		name   string
		readme string
		want   string
	}{
		{name: "complete", readme: complete},
		{name: "missing spec", readme: strings.ReplaceAll(complete, "(spec/b.md#part)", ""), want: "b.md"},
		{name: "missing folder", readme: strings.ReplaceAll(complete, "`internal/x`", "x"), want: "internal/x"},
		{name: "dead path", readme: complete + "see `internal/gone.go`\n", want: "internal/gone.go"},
		{name: "placeholder path", readme: complete +
			"`internal/model/event_<topic>.go` `scripts/render/*.js` `internal/store/migrations/NNNN_slug.sql`\n"},
		{name: "command and bare file", readme: complete + "`go test ./internal/api -update` `app.js`\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readmeGaps(tt.readme, specs, dirs, func(p string) bool { return slices.Contains(present, p) })
			if tt.want == "" {
				if len(got) != 0 {
					t.Errorf("gaps = %q, want none", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tt.want) {
				t.Errorf("gaps = %q, want one naming %s", got, tt.want)
			}
		})
	}
}

// TestQL47ReadmeIsComplete: see SCENARIOS QL-47.
func TestQL47ReadmeIsComplete(t *testing.T) {
	entries := func(dir string, keep func(fs.DirEntry) bool) []string {
		t.Helper()
		list, err := os.ReadDir(filepath.Join(ratchetRoot, dir))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range list {
			if keep(e) {
				names = append(names, e.Name())
			}
		}
		return names
	}
	specs := entries("docs/dev/spec", func(e fs.DirEntry) bool { return strings.HasSuffix(e.Name(), ".md") })
	var dirs []string
	for _, root := range []string{"cmd", "internal", "pkg"} {
		for _, name := range entries(root, fs.DirEntry.IsDir) {
			dirs = append(dirs, root+"/"+name)
		}
	}
	exists := func(p string) bool {
		_, err := os.Stat(filepath.Join(ratchetRoot, p))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return err == nil
	}
	for _, gap := range readmeGaps(ratchetFile(t, "docs/dev/README.md"), specs, dirs, exists) {
		t.Errorf("docs/dev/README.md: %s", gap)
	}
}
