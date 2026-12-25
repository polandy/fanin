package scope_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

const (
	adrSeries = `adr/(\d{4})-`
	migSeries = `migrations/(\d{4})_`
	adrOlder  = "docs/dev/adr/0026-x.md"
	adrOld    = "docs/dev/adr/0027-x.md"
	adrNew    = "docs/dev/adr/0028-x.md"
	adrNext   = "docs/dev/adr/0029-x.md"
	adrOther  = "docs/dev/adr/0028-y.md"
	cmdZ      = "cmd/z.go"
	migOld    = "internal/store/migrations/0027_x.sql"
)

var errReserve = errors.New("store closed")

// renumberFacts allows adrOld and migOld, holds held in both series, and has no allowed file at the head.
func renumberFacts(t *testing.T, held ...int) (scope.Facts, *int) {
	t.Helper()
	series, err := clash.ParseSeries(nil)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	return scope.Facts{Allowed: []string{adrOld, migOld, "internal/a/"}, Series: series,
		Reserved: func() (map[string][]int, error) {
			reads++
			return map[string][]int{adrSeries: held, migSeries: held}, nil
		},
		AtHead: func(string) (bool, error) { return false, nil }}, &reads
}

// atHead makes f see the paths in the tree of the judged head.
func atHead(f *scope.Facts, paths ...string) {
	f.AtHead = func(p string) (bool, error) { return slices.Contains(paths, p), nil }
}

// inSeries replaces the series of f by the one with pattern, in which the task holds held.
func inSeries(f *scope.Facts, pattern string, held ...int) {
	series, err := clash.ParseSeries([]string{pattern})
	if err != nil {
		panic(err)
	}
	f.Series = series
	f.Reserved = func() (map[string][]int, error) { return map[string][]int{pattern: held}, nil }
}

// The file names of twoSeries: twoOld carries a number in each series, twoOldA and twoOldB renumber one each.
const (
	twoOld  = "m/migrations/0027_0001.sql"
	twoOldA = "m/migrations/0028_0001.sql"
	twoOldB = "m/migrations/0027_0002.sql"
)

// twoSeries allows twoOld under two series that each read one of its numbers, and holds the target number in each.
func twoSeries(f *scope.Facts) {
	patterns := []string{migSeries, `_(\d{4})\.sql`}
	series, err := clash.ParseSeries(patterns)
	if err != nil {
		panic(err)
	}
	f.Allowed, f.Series = []string{twoOld}, series
	f.Reserved = func() (map[string][]int, error) { return map[string][]int{patterns[0]: {28}, patterns[1]: {2}}, nil }
}

// see SCENARIOS CH-102
func TestResolveRenumberedCH102(t *testing.T) {
	rule := scope.RenumberedRule(adrSeries, "0028")
	tests := []struct {
		name    string
		patches []forge.FilePatch
	}{
		{"CH-102_git_rename_of_the_allowed_file", []forge.FilePatch{{Path: adrNew, From: adrOld}}},
		{"CH-102_added_while_the_diff_deletes_the_old_file", []forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOld, Deleted: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, reads := renumberFacts(t, 28)
			rest, im, err := scope.Resolve(f, []string{adrNew}, tt.patches)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if len(rest) != 0 {
				t.Fatalf("rest = %v, want none", rest)
			}
			if diff := cmp.Diff([]scope.Implied{{Path: adrNew, Rule: rule}}, im); diff != "" {
				t.Fatalf("implied -want +got:\n%s", diff)
			}
			if *reads != 1 {
				t.Fatalf("reservations read %d times, want once", *reads)
			}
			if diff := cmp.Diff([]string{adrNew}, scope.RenumberedPaths(append(im, scope.Implied{Path: cmdZ,
				Rule: scope.RuleTestSibling}))); diff != "" {
				t.Fatalf("RenumberedPaths -want +got:\n%s", diff)
			}
		})
	}
	t.Run("CH-102_fanin_scope_posts_success_naming_the_file", func(t *testing.T) {
		f, _ := renumberFacts(t, 28)
		fg := &patchForge{fakeForge: fakeForge{files: []string{adrNew}},
			patches: []forge.FilePatch{{Path: adrNew, From: adrOld}}}
		v, err := scope.PostFor(context.Background(), fg, repo, number, head, f)
		if err != nil {
			t.Fatalf("PostFor = %v", err)
		}
		want := []forge.Status{{Repo: repo, SHA: head, Context: scope.Context, State: forge.StatusSuccess,
			Description: scope.DescriptionInside + "; " + scope.DescriptionImplied + adrNew}}
		if diff := cmp.Diff(want, fg.posted); diff != "" {
			t.Fatalf("posted -want +got:\n%s", diff)
		}
		if diff := cmp.Diff([]scope.Implied{{Path: adrNew, Rule: rule}}, v.Implied); diff != "" {
			t.Fatalf("implied -want +got:\n%s", diff)
		}
	})
}

// see SCENARIOS CH-103
func TestResolveRenumberedCH103(t *testing.T) {
	tests := []struct {
		name  string
		held  []int
		patch forge.FilePatch
	}{
		{"CH-103_rename_to_an_unreserved_number", []int{29}, forge.FilePatch{Path: adrNew, From: adrOld}},
		{"CH-103_no_number_reserved", nil, forge.FilePatch{Path: adrNew, Added: true}},
		{"CH-103_added_file_of_another_name", []int{28}, forge.FilePatch{Path: adrOther, Added: true}},
		{"CH-103_rename_of_a_file_outside_the_scope", []int{28},
			forge.FilePatch{Path: adrNew, From: adrOlder}},
		{"CH-103_a_modified_file_is_judged_as_today", []int{28}, forge.FilePatch{Path: adrNew, Patch: "@@ -1 +1 @@\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := renumberFacts(t, tt.held...)
			rest, im, err := scope.Resolve(f, []string{tt.patch.Path}, []forge.FilePatch{tt.patch})
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff([]string{tt.patch.Path}, rest); diff != "" || len(im) != 0 {
				t.Fatalf("rest -want +got:\n%s, implied %v", diff, im)
			}
		})
	}
	t.Run("CH-103_no_patch_and_no_readers", func(t *testing.T) {
		f, _ := renumberFacts(t)
		f.Reserved, f.AtHead = nil, nil
		for _, patches := range [][]forge.FilePatch{nil, {{Path: adrNew, From: adrOld}}, {{Path: adrNew, Added: true}}} {
			rest, _, err := scope.Resolve(f, []string{adrNew}, patches)
			if err != nil || len(rest) != 1 {
				t.Fatalf("Resolve = %v, %v, want %s outside", rest, err, adrNew)
			}
		}
	})
}

// renumberCase is one change the strict rule refuses: Renumbered takes none of outside, Resolve keeps them all.
type renumberCase struct {
	name    string
	facts   func(f *scope.Facts)
	outside []string
	patches []forge.FilePatch
}

// strictCases are the refusals of the strict rule (SCENARIOS CH-104): A only the number differs, B the old file is
// gone and gives one target, C no protected path, D no shared path.
var strictCases = []renumberCase{
	{"CH-104_A_another_slug", nil, []string{adrOther},
		[]forge.FilePatch{{Path: adrOther, From: adrOld}}},
	{"CH-104_A_another_complete_extension", func(f *scope.Facts) { f.Allowed = []string{"m/migrations/0027_x.up.sql"} },
		[]string{"m/migrations/0028_x.down.sql"},
		[]forge.FilePatch{{Path: "m/migrations/0028_x.down.sql", From: "m/migrations/0027_x.up.sql"}}},
	{"CH-104_A_another_slug_of_a_migration", nil, []string{"internal/store/migrations/0028_other.sql"},
		[]forge.FilePatch{{Path: "internal/store/migrations/0028_other.sql", From: migOld}}},
	{"CH-104_A_another_extension", nil, []string{"docs/dev/adr/0028-x.go"},
		[]forge.FilePatch{{Path: "docs/dev/adr/0028-x.go", From: adrOld}}},
	{"CH-104_A_into_another_directory", nil, []string{"cmd/fanind/migrations/0028_x/main_test.go"},
		[]forge.FilePatch{{Path: "cmd/fanind/migrations/0028_x/main_test.go", From: migOld}}},
	{"CH-104_A_into_another_directory_same_name", nil, []string{"cmd/fanind/migrations/0028_x.sql"},
		[]forge.FilePatch{{Path: "cmd/fanind/migrations/0028_x.sql", From: migOld}}},
	{"CH-104_A_into_a_sibling_series_directory", nil, []string{"internal/adr/0028-x.md"},
		[]forge.FilePatch{{Path: "internal/adr/0028-x.md", From: adrOld}}},
	{"CH-104_A_into_a_subdirectory_after_the_number", nil, []string{"docs/dev/adr/0028-x.md/main.go"},
		[]forge.FilePatch{{Path: "docs/dev/adr/0028-x.md/main.go", From: adrOld}}},
	{"CH-104_A_from_another_series", nil, []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: migOld}}},
	{"CH-104_A_outside_any_series", func(f *scope.Facts) { f.Allowed = []string{"docs/notes/0027-x.md"} },
		[]string{"docs/notes/0028-x.md"}, []forge.FilePatch{{Path: "docs/notes/0028-x.md", From: "docs/notes/0027-x.md"}}},
	{"CH-104_A_into_a_series_from_outside_it", func(f *scope.Facts) { f.Allowed = []string{"docs/notes/x.md"} },
		[]string{adrNew}, []forge.FilePatch{{Path: adrNew, From: "docs/notes/x.md"}}},
	{"CH-104_A_the_number_is_in_a_directory_name",
		func(f *scope.Facts) { f.Allowed = []string{"m/migrations/0027_x/up.sql"} }, []string{"m/migrations/0028_x/up.sql"},
		[]forge.FilePatch{{Path: "m/migrations/0028_x/up.sql", From: "m/migrations/0027_x/up.sql"}}},
	{"CH-104_A_the_old_file_is_allowed_by_a_glob_only",
		func(f *scope.Facts) { f.Allowed = []string{"docs/dev/adr/0027-*.md"} }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, From: adrOld}}},
	{"CH-104_A_a_bracket_glob_entry_is_no_literal_source",
		func(f *scope.Facts) { f.Allowed = []string{"m/migrations/0027_[ab].sql"} }, []string{"m/migrations/0028_[ab].sql"},
		[]forge.FilePatch{{Path: "m/migrations/0028_[ab].sql", From: "m/migrations/0027_[ab].sql"}}},
	{"CH-104_A_a_star_glob_entry_is_no_literal_source",
		func(f *scope.Facts) { f.Allowed = []string{"m/migrations/0027_*.sql"} }, []string{"m/migrations/0028_*.sql"},
		[]forge.FilePatch{{Path: "m/migrations/0028_*.sql", From: "m/migrations/0027_*.sql"}}},
	{"CH-104_A_a_brace_entry_is_no_literal_source",
		func(f *scope.Facts) { f.Allowed = []string{"m/migrations/0027_{a,b}.sql"} }, []string{"m/migrations/0028_{a,b}.sql"},
		[]forge.FilePatch{{Path: "m/migrations/0028_{a,b}.sql", From: "m/migrations/0027_{a,b}.sql"}}},
	{"CH-104_A_an_escaped_entry_is_no_literal_source",
		func(f *scope.Facts) { f.Allowed = []string{`m/migrations/0027_\x.sql`} }, []string{`m/migrations/0028_\x.sql`},
		[]forge.FilePatch{{Path: `m/migrations/0028_\x.sql`, From: `m/migrations/0027_\x.sql`}}},
	{"CH-104_A_the_old_number_is_not_digits_only", func(f *scope.Facts) {
		f.Allowed = []string{"docs/dev/adr/a027-x.md"}
		inSeries(f, `adr/(\w{4})-`, 28)
	}, []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: "docs/dev/adr/a027-x.md"}}},
	{"CH-104_A_the_series_takes_a_part_of_the_number", func(f *scope.Facts) { inSeries(f, `adr/(\d{2})`, 1) },
		[]string{"docs/dev/adr/0127-x.md"}, []forge.FilePatch{{Path: "docs/dev/adr/0127-x.md", From: adrOld}}},
	{"CH-104_A_the_number_loses_its_zeros", func(f *scope.Facts) { inSeries(f, `adr/(\d+)-`, 28) },
		[]string{"docs/dev/adr/28-x.md"}, []forge.FilePatch{{Path: "docs/dev/adr/28-x.md", From: adrOld}}},
	{"CH-104_A_the_old_file_has_no_number", func(f *scope.Facts) {
		f.Allowed = []string{"docs/dev/adr/x.md"}
		inSeries(f, `adr/(?:(\d{4})-)?x`, 28)
	}, []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: "docs/dev/adr/x.md"}}},
	{"CH-104_B_the_old_file_stays_at_the_head", func(f *scope.Facts) { atHead(f, adrOld) }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOld, Deleted: true}}},
	{"CH-104_B_an_old_file_that_never_existed", nil, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, Added: true}}},
	{"CH-104_B_two_removed_files_fit_the_added_one", func(f *scope.Facts) { f.Allowed = []string{adrOlder, adrOld} },
		[]string{adrNew}, []forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOlder, Deleted: true},
			{Path: adrOld, Deleted: true}}},
	{"CH-104_B_a_rename_whose_source_is_still_in_the_head_tree", func(f *scope.Facts) { atHead(f, adrOld) },
		[]string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}}},
	{"CH-104_B_the_old_file_is_changed_not_removed", func(f *scope.Facts) { atHead(f, adrOld) }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOld, Added: true}}},
	{"CH-104_B_two_added_targets_of_one_source", nil, []string{adrNew, adrNext},
		[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrNext, Added: true}, {Path: adrOld, Deleted: true}}},
	{"CH-104_B_a_second_target_of_one_source_is_inside_the_scope",
		func(f *scope.Facts) { f.Allowed = []string{adrOld, adrNext} }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrNext, Added: true}, {Path: adrOld, Deleted: true}}},
	{"CH-104_B_a_rename_and_an_added_target_of_one_source", nil, []string{adrNew, adrNext},
		[]forge.FilePatch{{Path: adrNew, From: adrOld}, {Path: adrNext, Added: true}}},
	{"CH-104_B_an_old_file_renamed_to_another_name_is_no_source_of_an_added_one", nil, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: "src/other.md", From: adrOld}}},
	{"CH-104_B_two_series_give_one_old_file_two_targets", twoSeries, []string{twoOldA, twoOldB},
		[]forge.FilePatch{{Path: twoOldA, Added: true}, {Path: twoOldB, Added: true}, {Path: twoOld, Deleted: true}}},
	{"CH-104_B_no_head_tree_reader", func(f *scope.Facts) { f.AtHead = nil }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, From: adrOld}}},
	{"CH-104_C_a_secret_like_file", func(f *scope.Facts) { f.Allowed = []string{"docs/dev/adr/0027-secret.md"} },
		[]string{"docs/dev/adr/0028-secret.md"},
		[]forge.FilePatch{{Path: "docs/dev/adr/0028-secret.md", From: "docs/dev/adr/0027-secret.md"}}},
	{"CH-104_C_a_guard_path_source", func(f *scope.Facts) { f.Guard = []string{adrOld} }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, From: adrOld}}},
	{"CH-104_C_a_guard_path_target", func(f *scope.Facts) { f.Guard = []string{"docs/dev/adr/0028-*"} },
		[]string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}}},
	{"CH-104_C_a_workflow_source", func(f *scope.Facts) { f.Allowed = []string{".github/adr/0027-x.md"} },
		[]string{".github/adr/0028-x.md"}, []forge.FilePatch{{Path: ".github/adr/0028-x.md", From: ".github/adr/0027-x.md"}}},
	{"CH-104_D_a_loosened_shared_path", func(f *scope.Facts) { f.Shared = []string{adrNew} }, []string{adrNew},
		[]forge.FilePatch{{Path: adrNew, From: adrOld, Patch: "@@ -1 +1,2 @@\n+loosen\n"}}},
}

// see SCENARIOS CH-104
func TestResolveRenumberedCH104(t *testing.T) {
	for _, tt := range strictCases {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := renumberFacts(t, 28, 29)
			if tt.facts != nil {
				tt.facts(&f)
			}
			got, err := scope.Renumbered(f, tt.outside, tt.patches)
			if err != nil || len(got) != 0 {
				t.Fatalf("Renumbered = %v, %v, want none", got, err)
			}
			rest, im, err := scope.Resolve(f, tt.outside, tt.patches)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff(tt.outside, rest); diff != "" || len(im) != 0 {
				t.Fatalf("rest -want +got:\n%s, implied %v", diff, im)
			}
		})
	}
	t.Run("CH-104_positive_control_one_source_one_target", func(t *testing.T) {
		f, _ := renumberFacts(t, 28, 29)
		got, err := scope.Renumbered(f, []string{adrNew}, []forge.FilePatch{{Path: adrNew, From: adrOld}})
		if err != nil || len(got) != 1 {
			t.Fatalf("Renumbered = %v, %v, want %s", got, err, adrNew)
		}
	})
	t.Run("CH-104_a_rename_of_another_file_is_no_second_target", func(t *testing.T) {
		f, _ := renumberFacts(t, 28, 29)
		patches := []forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOld, Deleted: true},
			{Path: adrNext, From: "docs/notes/x.md"}}
		got, err := scope.Renumbered(f, []string{adrNew}, patches)
		if err != nil || len(got) != 1 {
			t.Fatalf("Renumbered = %v, %v, want %s", got, err, adrNew)
		}
	})
}

// see SCENARIOS CH-105
func TestResolveRenumberedCH105(t *testing.T) {
	moved := []forge.FilePatch{{Path: adrNew, Added: true}, {Path: adrOld, Deleted: true}}
	t.Run("CH-105_unreadable_reservations", func(t *testing.T) {
		f, _ := renumberFacts(t, 28)
		f.Reserved = func() (map[string][]int, error) { return nil, errReserve }
		patches := []forge.FilePatch{{Path: adrNew, From: adrOld}}
		if _, _, err := scope.Resolve(f, []string{adrNew}, patches); !errors.Is(err, errReserve) {
			t.Fatalf("Resolve = %v, want %v", err, errReserve)
		}
		fg := &patchForge{fakeForge: fakeForge{files: []string{adrNew}}, patches: patches}
		if _, err := scope.PostFor(context.Background(), fg, repo, number, head, f); !errors.Is(err, errReserve) ||
			len(fg.posted) != 0 {
			t.Fatalf("PostFor = %v after %d posts, want %v and no status", err, len(fg.posted), errReserve)
		}
	})
	t.Run("CH-105_unreadable_head_tree", func(t *testing.T) {
		f, _ := renumberFacts(t, 28)
		f.AtHead = func(string) (bool, error) { return false, errReserve }
		if _, _, err := scope.Resolve(f, []string{adrNew}, moved); !errors.Is(err, errReserve) {
			t.Fatalf("Resolve = %v, want %v", err, errReserve)
		}
	})
	t.Run("CH-105_no_candidate_reads_nothing", func(t *testing.T) {
		f, reads := renumberFacts(t, 28)
		f.Allowed = []string{"internal/a/"}
		f.AtHead = func(string) (bool, error) { return false, errReserve }
		rest, _, err := scope.Resolve(f, []string{cmdZ, adrNew}, []forge.FilePatch{{Path: cmdZ, Added: true},
			{Path: adrNew, Added: true}})
		if err != nil || len(rest) != 2 || *reads != 0 {
			t.Fatalf("Resolve = %v, %v after %d reads, want both outside without a read", rest, err, *reads)
		}
	})
}

// see SCENARIOS CH-102
func TestMarkChangesCH102(t *testing.T) {
	got := scope.MarkChanges([]forge.FilePatch{{Path: adrNew, Added: true, Patch: "@@\n"}},
		"M\x00cmd/z.go\x00R096\x00"+adrOld+"\x00"+adrNew+"\x00D\x00gone.md\x00A\x00new.md\x00")
	want := []forge.FilePatch{{Path: adrNew, Added: true, Patch: "@@\n", From: adrOld}, {Path: cmdZ},
		{Path: "gone.md", Deleted: true}, {Path: "new.md", Added: true}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("MarkChanges -want +got:\n%s", diff)
	}
}

// see SCENARIOS CH-102
func TestInSeriesCH102(t *testing.T) {
	series, err := clash.ParseSeries(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !scope.InSeries(series, []string{cmdZ, adrNew}) || scope.InSeries(series, []string{cmdZ}) {
		t.Fatal("InSeries does not tell a series file from another")
	}
}
