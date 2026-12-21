package scope_test

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

const (
	openFile       = "scripts/scenario-open.txt"
	baselineFile   = "quality/baseline.json"
	hunk           = "@@ -1,2 +1,1 @@\n"
	sharedScopeDir = "internal/a/"
	qualityGlob    = "quality/**"
)

var sharedFiles = []string{openFile, baselineFile}

var (
	tighterOpen     = forge.FilePatch{Path: openFile, Patch: hunk + "-AW-31\tno signal yet\n"}
	tighterBaseline = forge.FilePatch{Path: baselineFile,
		Patch: hunk + "-  \"scenario_open\": 116,\n+  \"scenario_open\": 115,\n"}
	looserOpen     = forge.FilePatch{Path: openFile, Patch: hunk + "+AW-99\tnot yet\n"}
	looserBaseline = forge.FilePatch{Path: baselineFile,
		Patch: hunk + "-  \"scenario_open\": 116,\n+  \"scenario_open\": 117,\n"}
)

// TestResolveSC34SharedTightened: a tightened shared path the task does not own is in scope (SCENARIOS SC-34).
func TestResolveSC34SharedTightened(t *testing.T) {
	facts := scope.Facts{Allowed: []string{sharedScopeDir}, Shared: sharedFiles, Guard: []string{qualityGlob}}
	rest, im, err := scope.Resolve(facts, sharedFiles, []forge.FilePatch{tighterOpen, tighterBaseline})
	if err != nil {
		t.Fatalf("Resolve = %v", err)
	}
	want := []scope.Implied{{Path: openFile, Rule: scope.RuleShared}, {Path: baselineFile, Rule: scope.RuleShared}}
	if diff := cmp.Diff(want, im); diff != "" || len(rest) != 0 {
		t.Fatalf("implied -want +got:\n%s\nrest %v, want none", diff, rest)
	}
}

// TestResolveSC35SharedLoosened: a loosened or unreadable shared path stays outside the scope (SCENARIOS SC-35).
func TestResolveSC35SharedLoosened(t *testing.T) {
	tests := []struct {
		name    string
		facts   scope.Facts
		patches []forge.FilePatch
	}{
		{"SC-35_open_line_added", scope.Facts{Shared: sharedFiles}, []forge.FilePatch{looserOpen, looserBaseline}},
		{"SC-35_no_patch", scope.Facts{Shared: sharedFiles}, nil},
		{"SC-35_not_configured", scope.Facts{}, []forge.FilePatch{tighterOpen, tighterBaseline}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.facts.Allowed = []string{sharedScopeDir}
			rest, im, err := scope.Resolve(tt.facts, sharedFiles, tt.patches)
			if err != nil {
				t.Fatalf("Resolve = %v", err)
			}
			if diff := cmp.Diff(sharedFiles, rest); diff != "" || len(im) != 0 {
				t.Fatalf("rest -want +got:\n%s\nimplied %v, want none", diff, im)
			}
		})
	}
}

// TestPostForSC34Shared: fanin/scope is green for a tightening of an unowned shared path, red for a loosening
// (SCENARIOS SC-34, SC-35).
func TestPostForSC34Shared(t *testing.T) {
	tests := []struct {
		name    string
		patches []forge.FilePatch
		want    forge.StatusState
	}{
		{"SC-34_tightened", []forge.FilePatch{tighterOpen, tighterBaseline}, forge.StatusSuccess},
		{"SC-35_loosened", []forge.FilePatch{tighterOpen, looserBaseline}, forge.StatusFailure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &patchForge{fakeForge: fakeForge{files: append([]string{"internal/a/x.go"}, sharedFiles...)},
				patches: tt.patches}
			v, err := scope.PostFor(context.Background(), f, repo, number, "abc",
				scope.Facts{Allowed: []string{sharedScopeDir}, Shared: sharedFiles})
			if err != nil {
				t.Fatalf("PostFor = %v", err)
			}
			if v.State != tt.want || len(f.posted) != 1 || f.posted[0].State != tt.want {
				t.Fatalf("state = %s, posted %+v, want %s", v.State, f.posted, tt.want)
			}
		})
	}
}

// TestCheckWidenSC35Shared: fanind never widens a scope onto a shared path, so a loosening goes to the owner
// (SCENARIOS SC-35).
func TestCheckWidenSC35Shared(t *testing.T) {
	for _, q := range []bool{false, true} {
		f := scope.WidenFacts{Paths: []string{baselineFile}, Shared: sharedFiles, Enabled: true, Question: q,
			Others: [][]string{{baselineFile}}}
		if got := scope.CheckWiden(f); got != scope.RefusedShared {
			t.Errorf("question=%v: CheckWiden = %q, want %q", q, got, scope.RefusedShared)
		}
	}
}

// TestPathsOverlapSC34Shared: shared entries in two scopes are no overlap (SCENARIOS SC-34).
func TestPathsOverlapSC34Shared(t *testing.T) {
	overlap := scope.PathsOverlapExcept(sharedFiles)
	cases := []struct {
		name string
		a, b []string
		want bool
	}{
		{"SC-34_only_shared_in_common", []string{sharedScopeDir, baselineFile}, []string{"internal/b/", baselineFile, openFile}, false},
		{"SC-34_only_shared_files", []string{openFile}, []string{openFile}, false},
		{"SC-34_glob_over_shared", []string{qualityGlob}, []string{baselineFile}, false},
		{"SC-34_other_paths_still_overlap", []string{sharedScopeDir, openFile}, []string{"internal/a/x.go"}, true},
		{"SC-34_unscoped_overlaps_all", nil, []string{openFile}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := overlap(c.a, c.b); got != c.want {
				t.Errorf("overlap(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}
