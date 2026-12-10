package scope_test

import (
	"testing"

	"github.com/polandy/fanin/internal/scope"
)

// see SCENARIOS SC-18
func TestDisjointSC18(t *testing.T) {
	tests := []struct {
		name string
		a, b []string
		want bool
	}{
		{"SC-18_sibling_directories_are_disjoint", []string{"internal/gate/"}, []string{"internal/sched/"}, true},
		{"SC-18_a_directory_and_a_file_below_it_overlap", []string{internalDir}, []string{"internal/sched/pileup.go"}, false},
		{"SC-18_a_nested_directory_overlaps_its_parent", []string{"internal/sched/testdata/"}, []string{internalDir}, false},
		{"SC-18_equal_files_overlap", []string{readme}, []string{readme}, false},
		{"SC-18_different_files_are_disjoint", []string{readme}, []string{"go.mod"}, true},
		{"SC-18_a_file_and_a_directory_of_the_same_name_are_disjoint", []string{"notes"}, []string{"notes/a.md"}, true},
		{"SC-18_a_star_overlaps_a_file_it_matches", []string{"internal/*/x.go"}, []string{"internal/gate/x.go"}, false},
		{"SC-18_a_star_stays_in_one_directory", []string{"internal/*.go"}, []string{"internal/gate/y.go"}, true},
		{"SC-18_different_suffixes_are_disjoint", []string{"notes/*.md"}, []string{"notes/*.go"}, true},
		{"SC-18_different_prefixes_are_disjoint", []string{"notes/a*"}, []string{"notes/b*"}, true},
		{"SC-18_two_wildcards_that_may_meet_overlap", []string{"notes/c*"}, []string{"notes/*.txt"}, false},
		{"SC-18_a_question_mark_overlaps_a_matching_file", []string{"cmd/fanin?/main.go"}, []string{"cmd/fanind/main.go"}, false},
		{"SC-18_a_bracket_class_overlaps_conservatively", []string{"x/[ab]*.go"}, []string{"x/[bc]*.go"}, false},
		{"SC-18_double_star_overlaps_any_depth", []string{"**/x_test.go"}, []string{"internal/sched/x_test.go"}, false},
		{"SC-18_double_star_overlaps_zero_directories", []string{"internal/**/b.go"}, []string{"internal/b.go"}, false},
		{"SC-18_double_star_under_disjoint_roots_is_disjoint", []string{"web/**"}, []string{"internal/**/*.go"}, true},
		{"SC-18_two_double_stars_overlap", []string{"**/*.go"}, []string{"site/**"}, false},
		{"SC-18_double_star_with_disjoint_suffixes_is_disjoint", []string{"**/*.go"}, []string{"**/*.md"}, true},
		{"SC-18_double_star_overlaps_a_nested_directory", []string{"internal/**/testdata/"}, []string{"internal/sched/testdata/x.json"}, false},
		{"SC-18_a_bare_double_star_overlaps_everything", []string{"**"}, []string{"a/b/c"}, false},
		{"SC-18_an_escaped_bracket_is_literal", []string{`web/\[id\]/`}, []string{`web/\[id\]/page.ts`}, false},
		{"SC-18_one_overlapping_pair_of_many_overlaps", []string{"api/", "man/"}, []string{"lib/", "man/user/x.md"}, false},
		{"SC-18_every_pair_disjoint_is_disjoint", []string{"api/", "man/"}, []string{"lib/", "bin/"}, true},
		{"SC-18_no_paths_overlap_everything", nil, []string{"web/"}, false},
		{"SC-18_no_paths_on_the_other_side_overlap_everything", []string{"web/"}, nil, false},
		{"SC-18_two_empty_scopes_overlap", nil, nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := scope.Disjoint(tc.a, tc.b); got != tc.want {
				t.Errorf("Disjoint(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			if got := scope.Disjoint(tc.b, tc.a); got != tc.want {
				t.Errorf("Disjoint(%q, %q) = %v, want %v (symmetric)", tc.b, tc.a, got, tc.want)
			}
		})
	}
}
