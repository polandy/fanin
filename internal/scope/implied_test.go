package scope_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clash"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

const (
	learnScenarios = "docs/dev/scenarios/LR-learning-loop.md"
	learnSpec      = "docs/dev/spec/learn.md"
	eventFile      = "internal/model/event.go"
	streamTypes    = "scripts/render/stream-types.json"
	snapshotGolden = "internal/api/testdata/snapshot.golden.json"
	learnPrompt    = "Implement LR-10 for the learn task."
	otherJSON      = "internal/api/other.json"
	srcX           = "internal/a/x.go"
	testX          = "internal/a/x_test.go"
	scenarioPage   = "# LR\n\n[spec](../spec/learn.md)\n\n**LR-10**\n- Given: x\n"
)

func readFrom(files map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if b, ok := files[p]; ok {
			return []byte(b), nil
		}
		return nil, fs.ErrNotExist
	}
}

// listFrom lists the files of files under dir, as os.ReadDir would; a dir without a file is fs.ErrNotExist.
func listFrom(files map[string]string) func(string) ([]string, error) {
	return func(dir string) ([]string, error) {
		var out []string
		for p := range files {
			if path.Dir(p) == strings.TrimSuffix(dir, "/") {
				out = append(out, path.Base(p))
			}
		}
		if len(out) == 0 {
			return nil, fs.ErrNotExist
		}
		return out, nil
	}
}

func TestResolveSC21TestSibling(t *testing.T) {
	allowed := []string{"internal/learn/learn_task.go", "web/stats.js", "internal/gate/"}
	tests := []struct {
		name string
		file string
		rest bool
	}{
		{"go sibling", "internal/learn/learn_task_test.go", false},
		{"js sibling", "web/stats.test.js", false},
		{"new test of a file inside an allowed dir", "internal/gate/new_test.go", false},
		{"non-sibling test", "internal/learn/other_test.go", true},
		{"test of a file in another dir", "internal/store/learn_task_test.go", true},
		{"plain file", "internal/learn/other.go", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rest, im, err := scope.Resolve(scope.Facts{Allowed: allowed}, []string{tt.file}, nil)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if tt.rest {
				if diff := cmp.Diff([]string{tt.file}, rest); diff != "" || len(im) != 0 {
					t.Fatalf("rest -want +got:\n%s\nimplied %v, want none", diff, im)
				}
				return
			}
			if len(rest) != 0 || len(im) != 1 || im[0].Path != tt.file {
				t.Fatalf("rest %v implied %v, want %s implied", rest, im, tt.file)
			}
		})
	}
}

func TestResolveSC21ProtectedNeverImplied(t *testing.T) {
	allowed := []string{".github/ci.go", "internal/guarded/x.go", "internal/scope/widen.go"}
	files := []string{".github/ci_test.go", "internal/guarded/x_test.go", "internal/scope/widen_test.go"}
	rest, im, err := scope.Resolve(scope.Facts{Allowed: allowed, Guard: []string{"internal/guarded/"}}, files, nil)
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	if diff := cmp.Diff([]string{".github/ci_test.go", "internal/guarded/x_test.go"}, rest); diff != "" {
		t.Fatalf("rest -want +got:\n%s", diff)
	}
	if diff := cmp.Diff([]scope.Implied{{Path: "internal/scope/widen_test.go", Rule: scope.RuleTestSibling}}, im); diff != "" {
		t.Fatalf("implied -want +got:\n%s", diff)
	}
}

// TestResolveSC22CitedDocs: see SCENARIOS SC-22.
func TestResolveSC22CitedDocs(t *testing.T) {
	pages := map[string]string{learnScenarios: scenarioPage, "docs/dev/scenarios/QD-quota-dispatch.md": "# QD\n\n**QD-1**\n"}
	tests := []struct {
		name  string
		text  string
		files []string
		want  []string
		rest  []string
	}{
		{"scenario page and linked spec page", learnPrompt, []string{learnScenarios, learnSpec}, []string{learnScenarios, learnSpec}, nil},
		{"scenario page not cited", "Implement QD-1.", []string{learnScenarios}, nil, []string{learnScenarios}},
		{"cited ID missing from its page", "Implement LR-99.", []string{learnScenarios}, nil, []string{learnScenarios}},
		{"spec page of another area", learnPrompt, []string{"docs/dev/spec/gate.md"}, nil, []string{"docs/dev/spec/gate.md"}},
		{"cited page without a file", "see ZZ-1", []string{"docs/dev/scenarios/ZZ-none.md"}, nil, []string{"docs/dev/scenarios/ZZ-none.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rest, im, err := scope.Resolve(scope.Facts{Allowed: []string{"internal/learn/"}, Text: tt.text,
				Read: readFrom(pages), List: listFrom(pages)}, tt.files, nil)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff(tt.rest, rest); diff != "" {
				t.Fatalf("rest -want +got:\n%s", diff)
			}
			if diff := cmp.Diff(tt.want, scope.ImpliedPaths(im)); tt.want != nil && diff != "" || len(im) != len(tt.want) {
				t.Fatalf("implied %v, want %v", im, tt.want)
			}
			for _, i := range im {
				if i.Rule != scope.RuleCitedDoc {
					t.Errorf("%s rule = %q, want %q", i.Path, i.Rule, scope.RuleCitedDoc)
				}
			}
		})
	}
}

func TestResolveSC22UnreadablePageIsAnError(t *testing.T) {
	boom := errors.New("disk")
	_, _, err := scope.Resolve(scope.Facts{Allowed: []string{"a/"}, Text: learnPrompt,
		Read: func(string) ([]byte, error) { return nil, boom },
		List: listFrom(map[string]string{learnScenarios: scenarioPage})}, []string{learnScenarios}, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("Resolve = %v, want the read error", err)
	}
}

func TestResolveSC22UnlistableDirIsAnError(t *testing.T) {
	boom := errors.New("disk")
	_, _, err := scope.Resolve(scope.Facts{Allowed: []string{"a/"}, Text: learnPrompt, Read: readFrom(nil),
		List: func(string) ([]string, error) { return nil, boom }}, []string{learnScenarios}, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("Resolve = %v, want the list error", err)
	}
}

func TestResolveSC22ProtectedCitedDoc(t *testing.T) {
	pages := map[string]string{learnScenarios: scenarioPage}
	rest, im, err := scope.Resolve(scope.Facts{Allowed: []string{"a/"}, Text: learnPrompt, Read: readFrom(pages), List: listFrom(pages),
		Guard: []string{"docs/dev/spec/"}}, []string{learnSpec, learnScenarios}, nil)
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	if diff := cmp.Diff([]string{learnSpec}, rest); diff != "" || len(im) != 1 || im[0].Path != learnScenarios {
		t.Fatalf("rest -want +got:\n%s\nimplied %v, want only %s", diff, im, learnScenarios)
	}
}

// TestResolveSC23Registry: see SCENARIOS SC-23.
func TestResolveSC23Registry(t *testing.T) {
	add := forge.FilePatch{Path: eventFile, Patch: "@@ -1 +1,2 @@\n+\tEventScopeImplied EventType = \"scope_implied\"\n"}
	other := forge.FilePatch{Path: eventFile, Patch: "@@ -1 +1 @@\n-\t// old\n+\t// new\n"}
	otherType := forge.FilePatch{Path: eventFile, Patch: "@@ -1 +1 @@\n+\tTaskX TaskState = \"x\"\n"}
	wrongFile := forge.FilePatch{Path: "internal/model/task.go", Patch: add.Patch}
	tests := []struct {
		name    string
		patches []forge.FilePatch
		want    bool
	}{
		{"a value added", []forge.FilePatch{add}, true},
		{"only a comment changed", []forge.FilePatch{other}, false},
		{"a value of another type", []forge.FilePatch{otherType}, false},
		{"constant added in another file", []forge.FilePatch{wrongFile}, false},
		{"no patch", nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rest, im, err := scope.Resolve(scope.Facts{Allowed: []string{eventFile}},
				[]string{streamTypes, snapshotGolden, otherJSON}, tt.patches)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			wantRest := []string{otherJSON}
			if !tt.want {
				wantRest = []string{streamTypes, snapshotGolden, otherJSON}
			}
			if diff := cmp.Diff(wantRest, rest); diff != "" {
				t.Fatalf("rest -want +got:\n%s", diff)
			}
			if tt.want && (len(im) != 2 || im[0].Rule != scope.RuleRegistry) {
				t.Fatalf("implied %v, want both fixtures by %s", im, scope.RuleRegistry)
			}
		})
	}
}

func TestPostForSC21(t *testing.T) {
	f := &patchForge{fakeForge: fakeForge{files: []string{srcX, testX,
		"internal/a/y_test.go", workflowFile}}}
	v, err := scope.PostFor(context.Background(), f, repo, number, head, scope.Facts{
		Allowed: []string{srcX}})
	if err != nil {
		t.Fatalf("PostFor = %v", err)
	}
	want := []forge.Status{{Repo: repo, SHA: head, Context: scope.Context, State: forge.StatusFailure,
		Description: scope.DescriptionOutside + "internal/a/y_test.go, .github/workflows/ci.yml"}}
	if diff := cmp.Diff(want, f.posted); diff != "" || v.State != forge.StatusFailure {
		t.Fatalf("posted -want +got:\n%s", diff)
	}
	if diff := cmp.Diff([]scope.Implied{{Path: testX, Rule: scope.RuleTestSibling}}, v.Implied); diff != "" {
		t.Fatalf("implied -want +got:\n%s", diff)
	}
	f = &patchForge{fakeForge: fakeForge{files: []string{srcX, testX}}}
	v, err = scope.PostFor(context.Background(), f, repo, number, head, scope.Facts{Allowed: []string{srcX}})
	if err != nil {
		t.Fatalf("PostFor = %v", err)
	}
	want = []forge.Status{{Repo: repo, SHA: head, Context: scope.Context, State: forge.StatusSuccess,
		Description: scope.DescriptionInside + "; " + scope.DescriptionImplied + testX}}
	if diff := cmp.Diff(want, f.posted); diff != "" || v.State != forge.StatusSuccess {
		t.Fatalf("posted -want +got:\n%s", diff)
	}
}

// TestListDirSC22: see SCENARIOS SC-22.
func TestListDirSC22(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "LR-learning-loop.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := scope.ListDir(dir)
	if err != nil {
		t.Fatalf("ListDir = %v", err)
	}
	if diff := cmp.Diff([]string{"LR-learning-loop.md"}, got); diff != "" {
		t.Fatalf("names -want +got:\n%s", diff)
	}
	if _, err := scope.ListDir(filepath.Join(dir, "none")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ListDir of a missing dir = %v, want fs.ErrNotExist", err)
	}
}

const (
	adrSeries = `adr/(\d{4})-`
	adrOld    = "docs/dev/adr/0027-x.md"
	adrNew    = "docs/dev/adr/0028-x.md"
	cmdZ      = "cmd/z.go"
)

var errReserve = errors.New("store closed")

// renumberFacts allows adrOld and holds number held of the ADR series.
func renumberFacts(t *testing.T, held ...int) (scope.Facts, *int) {
	t.Helper()
	series, err := clash.ParseSeries(nil)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	return scope.Facts{Allowed: []string{adrOld, "internal/a/"}, Series: series,
		Reserved: func() (map[string][]int, error) {
			reads++
			return map[string][]int{adrSeries: held, `migrations/(\d{4})_`: held}, nil
		}}, &reads
}

// see SCENARIOS CH-95
func TestResolveRenumberedCH95(t *testing.T) {
	rule := scope.RenumberedRule(adrSeries, "0028")
	tests := []struct {
		name  string
		patch forge.FilePatch
	}{
		{"CH-95_git_rename_of_the_allowed_file", forge.FilePatch{Path: adrNew, From: adrOld}},
		{"CH-95_rename_with_a_new_slug", forge.FilePatch{Path: "docs/dev/adr/0028-y.md", From: adrOld}},
		{"CH-95_file_new_on_the_branch_shows_as_added", forge.FilePatch{Path: adrNew, Added: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, reads := renumberFacts(t, 28)
			rest, im, err := scope.Resolve(f, []string{tt.patch.Path}, []forge.FilePatch{tt.patch})
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if len(rest) != 0 {
				t.Fatalf("rest = %v, want none", rest)
			}
			if diff := cmp.Diff([]scope.Implied{{Path: tt.patch.Path, Rule: rule}}, im); diff != "" {
				t.Fatalf("implied -want +got:\n%s", diff)
			}
			if *reads != 1 {
				t.Fatalf("reservations read %d times, want once", *reads)
			}
		})
	}
	t.Run("CH-95_fanin_scope_posts_success_naming_the_file", func(t *testing.T) {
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
	t.Run("CH-95_drop_renumbered_keeps_the_rest_outside", func(t *testing.T) {
		f, _ := renumberFacts(t, 28)
		got, err := scope.DropRenumbered(f, []string{adrNew, cmdZ},
			[]forge.FilePatch{{Path: adrNew, Added: true}, {Path: cmdZ, Added: true}})
		if err != nil {
			t.Fatalf("DropRenumbered = %v", err)
		}
		if diff := cmp.Diff([]string{cmdZ}, got); diff != "" {
			t.Fatalf("outside -want +got:\n%s", diff)
		}
	})
}

// see SCENARIOS CH-96
func TestResolveRenumberedCH96(t *testing.T) {
	tests := []struct {
		name  string
		held  []int
		patch forge.FilePatch
	}{
		{"CH-96_rename_to_an_unreserved_number", []int{29}, forge.FilePatch{Path: adrNew, From: adrOld}},
		{"CH-96_no_number_reserved", nil, forge.FilePatch{Path: adrNew, Added: true}},
		{"CH-96_added_file_of_another_name", []int{28}, forge.FilePatch{Path: "docs/dev/adr/0028-y.md", Added: true}},
		{"CH-96_rename_of_a_file_outside_the_scope", []int{28},
			forge.FilePatch{Path: adrNew, From: "docs/dev/adr/0026-x.md"}},
		{"CH-96_a_modified_file_is_judged_as_today", []int{28}, forge.FilePatch{Path: adrNew, Patch: "@@ -1 +1 @@\n"}},
		{"CH-96_never_a_protected_path", []int{28},
			forge.FilePatch{Path: ".github/adr/0028-x.md", From: ".github/adr/0027-x.md"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := renumberFacts(t, tt.held...)
			f.Allowed = append(f.Allowed, ".github/adr/0027-x.md")
			rest, im, err := scope.Resolve(f, []string{tt.patch.Path}, []forge.FilePatch{tt.patch})
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff([]string{tt.patch.Path}, rest); diff != "" || len(im) != 0 {
				t.Fatalf("rest -want +got:\n%s, implied %v", diff, im)
			}
		})
	}
	t.Run("CH-96_no_patch_and_no_reservation_reader", func(t *testing.T) {
		f, _ := renumberFacts(t)
		f.Reserved = nil
		patch := forge.FilePatch{Path: adrNew, From: adrOld}
		for _, patches := range [][]forge.FilePatch{nil, {patch}} {
			rest, _, err := scope.Resolve(f, []string{adrNew}, patches)
			if err != nil || len(rest) != 1 {
				t.Fatalf("Resolve = %v, %v, want %s outside", rest, err, adrNew)
			}
		}
	})
}

// see SCENARIOS CH-97
func TestResolveRenumberedCH97(t *testing.T) {
	tests := []struct {
		name    string
		allowed string
		patch   forge.FilePatch
	}{
		{"CH-97_rename_outside_any_series", "docs/notes/0027-x.md",
			forge.FilePatch{Path: "docs/notes/0028-x.md", From: "docs/notes/0027-x.md"}},
		{"CH-97_rename_into_a_series_from_outside_it", "docs/notes/x.md",
			forge.FilePatch{Path: adrNew, From: "docs/notes/x.md"}},
		{"CH-97_rename_from_another_series", "internal/store/migrations/0027_x.sql",
			forge.FilePatch{Path: adrNew, From: "internal/store/migrations/0027_x.sql"}},
		{"CH-97_rename_into_another_directory", "internal/store/migrations/0045_resources.sql",
			forge.FilePatch{Path: "cmd/fanind/migrations/0028_x/main_test.go",
				From: "internal/store/migrations/0045_resources.sql"}},
		{"CH-97_rename_into_another_directory_same_name", "internal/store/migrations/0045_x.sql",
			forge.FilePatch{Path: "cmd/fanind/migrations/0028_x.sql", From: "internal/store/migrations/0045_x.sql"}},
		{"CH-97_rename_into_a_sibling_series_directory", adrOld,
			forge.FilePatch{Path: "internal/adr/0028-x.md", From: adrOld}},
		{"CH-97_rename_into_a_subdirectory_after_the_number", adrOld,
			forge.FilePatch{Path: "docs/dev/adr/0028-x/main.go", From: adrOld}},
		{"CH-97_rename_with_another_extension", adrOld, forge.FilePatch{Path: "docs/dev/adr/0028-x.go", From: adrOld}},
		{"CH-97_added_file_in_a_subdirectory_of_a_glob", "docs/dev/adr/0027-**",
			forge.FilePatch{Path: "docs/dev/adr/0028-x/main.go", Added: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _ := renumberFacts(t, 28)
			f.Allowed = []string{tt.allowed}
			got, err := scope.Renumbered(f, []string{tt.patch.Path}, []forge.FilePatch{tt.patch})
			if err != nil || len(got) != 0 {
				t.Fatalf("Renumbered = %v, %v, want none", got, err)
			}
			rest, im, err := scope.Resolve(f, []string{tt.patch.Path}, []forge.FilePatch{tt.patch})
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff([]string{tt.patch.Path}, rest); diff != "" || len(im) != 0 {
				t.Fatalf("rest -want +got:\n%s, implied %v", diff, im)
			}
		})
	}
}

// see SCENARIOS CH-97
func TestRenumberedGuardSourceCH97(t *testing.T) {
	f, _ := renumberFacts(t, 28)
	patches := []forge.FilePatch{{Path: adrNew, From: adrOld}}
	if got, err := scope.Renumbered(f, []string{adrNew}, patches); err != nil || len(got) != 1 {
		t.Fatalf("Renumbered = %v, %v, want %s as positive control", got, err, adrNew)
	}
	for _, guard := range []string{adrOld, "docs/dev/adr/0027-*"} {
		f.Guard = []string{guard}
		if got, err := scope.Renumbered(f, []string{adrNew}, patches); err != nil || len(got) != 0 {
			t.Fatalf("guard %s: Renumbered = %v, %v, want none: the source is a guard path", guard, got, err)
		}
	}
	f.Guard = nil
	f.Allowed = []string{".github/adr/0027-x.md"}
	moved := []forge.FilePatch{{Path: adrNew, From: ".github/adr/0027-x.md"}}
	if got, err := scope.Renumbered(f, []string{adrNew}, moved); err != nil || len(got) != 0 {
		t.Fatalf("Renumbered = %v, %v, want none: the source is protected", got, err)
	}
}

// see SCENARIOS CH-98
func TestResolveRenumberedCH98(t *testing.T) {
	f, _ := renumberFacts(t, 28)
	f.Reserved = func() (map[string][]int, error) { return nil, errReserve }
	patches := []forge.FilePatch{{Path: adrNew, From: adrOld}}
	if _, _, err := scope.Resolve(f, []string{adrNew}, patches); !errors.Is(err, errReserve) {
		t.Fatalf("Resolve = %v, want %v", err, errReserve)
	}
	if _, err := scope.DropRenumbered(f, []string{adrNew}, patches); !errors.Is(err, errReserve) {
		t.Fatalf("DropRenumbered = %v, want %v", err, errReserve)
	}
	fg := &patchForge{fakeForge: fakeForge{files: []string{adrNew}}, patches: patches}
	if _, err := scope.PostFor(context.Background(), fg, repo, number, head, f); !errors.Is(err, errReserve) ||
		len(fg.posted) != 0 {
		t.Fatalf("PostFor = %v after %d posts, want %v and no status", err, len(fg.posted), errReserve)
	}
	t.Run("CH-98_no_candidate_reads_no_reservation", func(t *testing.T) {
		f.Allowed = []string{"internal/a/"}
		rest, _, err := scope.Resolve(f, []string{cmdZ, adrNew}, []forge.FilePatch{{Path: cmdZ, Added: true},
			{Path: adrNew, Added: true}})
		if err != nil || len(rest) != 2 {
			t.Fatalf("Resolve = %v, %v, want both outside without a read", rest, err)
		}
	})
}

// see SCENARIOS CH-95
func TestInSeriesCH95(t *testing.T) {
	series, err := clash.ParseSeries(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !scope.InSeries(series, []string{cmdZ, adrNew}) || scope.InSeries(series, []string{cmdZ}) {
		t.Fatal("InSeries does not tell a series file from another")
	}
}
