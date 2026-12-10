package main

import (
	"testing"

	"github.com/polandy/fanin/internal/forge"
)

// see SCENARIOS SF-43
func TestCountPatchLines(t *testing.T) {
	cases := []struct {
		name  string
		files []forge.FilePatch
		want  int
	}{
		{"SF-43_no_files", nil, 0},
		{"SF-43_added_and_removed_lines_count", []forge.FilePatch{{Path: "a", Patch: "@@ -1,2 +1,2 @@\n ctx\n-old\n+new\n+more"}}, 3},
		{"SF-43_a_removed_dash_line_counts", []forge.FilePatch{{Path: "a", Patch: "@@ -1 +1 @@\n--- x\n+b"}}, 2},
		{"SF-43_every_file_counts", []forge.FilePatch{{Patch: "+a"}, {Patch: "-b"}}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := countPatchLines(c.files); got != c.want {
				t.Errorf("countPatchLines = %d, want %d", got, c.want)
			}
		})
	}
}
