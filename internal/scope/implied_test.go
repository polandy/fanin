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
		"internal/a/y_test.go", ".github/workflows/ci.yml"}}}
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
