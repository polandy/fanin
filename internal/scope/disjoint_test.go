package scope_test

import (
	"testing"

	"github.com/polandy/fanin/internal/scope"
)

// Paths the overlap cases share.
const (
	goMod   = "go.mod"
	dirDocs = "docs/"
	dirAPI  = "api/"
)

// see SCENARIOS CH-61: two allowed_paths lists overlap when some path could match an entry of both.
func TestPathsOverlapCH61(t *testing.T) {
	cases := []struct {
		name string
		a, b []string
		want bool
	}{
		{"CH-61_a_double_star_glob_overlaps_a_file_below_it", []string{"src/**"}, []string{"src/a.vue"}, true},
		{"CH-61_two_files_of_one_directory_do_not_overlap", []string{"scripts/a.sh"}, []string{"scripts/b.sh"}, false},
		{"CH-61_the_same_file_overlaps", []string{goMod}, []string{goMod}, true},
		{"CH-61_a_directory_overlaps_a_file_in_it", []string{dirDocs}, []string{"docs/user/a.md"}, true},
		{"CH-61_globs_of_sibling_directories_do_not_overlap", []string{"web/*.ts"}, []string{"api/*.go"}, false},
		{"CH-61_a_star_glob_overlaps_a_deeper_glob_conservatively", []string{"src/*.go"}, []string{"src/x/**"}, true},
		{"CH-61_one_overlapping_entry_of_many_overlaps", []string{"web/", goMod}, []string{dirAPI, goMod}, true},
		{"SC-31_an_exact_file_overlaps_a_glob_only_when_it_matches", []string{"cmd/fanin/*.go"},
			[]string{"cmd/fanin/testdata/a.golden"}, false},
		{"SC-31_an_exact_file_a_glob_matches_overlaps", []string{"cmd/**/testdata/**"},
			[]string{"cmd/fanin/testdata/a.golden"}, true},
		{"CH-61_an_empty_list_overlaps_everything", nil, []string{dirAPI}, true},
		{"CH-61_an_empty_other_list_overlaps_everything", []string{dirAPI}, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := scope.PathsOverlap(c.a, c.b); got != c.want {
				t.Errorf("PathsOverlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}
