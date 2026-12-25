package scope_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/scope"
)

const outsideDoc = "docs/x.md"

// see SCENARIOS SC-58
func TestPostForAdvisory(t *testing.T) {
	facts := scope.Facts{Allowed: []string{internalDir}, Advisory: true}
	t.Run("SC-58_files_outside_are_green_counted_and_in_the_verdict", func(t *testing.T) {
		f := &fakeForge{files: []string{internalDir + aGo, readme, outsideDoc}}
		v, err := scope.PostFor(t.Context(), f, repo, number, head, facts)
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]string{readme, outsideDoc}, v.Outside); d != "" || v.State != forge.StatusSuccess {
			t.Errorf("verdict = %+v, want success (-want +got outside):\n%s", v, d)
		}
		if want := fmt.Sprintf(scope.DescriptionAdvised, 2); len(f.posted) != 1 || f.posted[0].Description != want {
			t.Errorf("posted = %+v, want %q", f.posted, want)
		}
	})
	t.Run("SC-58_nothing_outside_reads_as_inside", func(t *testing.T) {
		f := &fakeForge{files: []string{internalDir + aGo}}
		if _, err := scope.PostFor(t.Context(), f, repo, number, head, facts); err != nil {
			t.Fatal(err)
		}
		if len(f.posted) != 1 || f.posted[0].Description != scope.DescriptionInside {
			t.Errorf("posted = %+v, want %q", f.posted, scope.DescriptionInside)
		}
	})
	t.Run("SC-58_an_unreadable_file_list_is_an_error_and_posts_nothing", func(t *testing.T) {
		f := &fakeForge{filesErr: errForge}
		if v, err := scope.PostFor(t.Context(), f, repo, number, head, facts); !errors.Is(err, errForge) || len(f.posted) != 0 {
			t.Errorf("PostFor = %+v, %v with %d posts; want the forge error and none", v, err, len(f.posted))
		}
	})
}

// see SCENARIOS SC-57
func TestAdvice(t *testing.T) {
	many := make([]string, 25)
	for i := range many {
		many[i] = fmt.Sprintf("d/%d.md", i)
	}
	if got := scope.Advice(many); !strings.Contains(got, "d/19.md and 5 more") || strings.Contains(got, "d/20.md") {
		t.Errorf("Advice = %q, want 20 names and 5 more", got)
	}
	if got := scope.Advice(nil); got != "" {
		t.Errorf("Advice(nil) = %q, want none", got)
	}
}

// see SCENARIOS SC-65
func TestPostForAdvisoryFloor(t *testing.T) {
	facts := scope.Facts{Allowed: []string{internalDir}, Shared: sharedFiles, Advisory: true}
	post := func(t *testing.T, f *patchForge, facts scope.Facts) (scope.Verdict, string) {
		t.Helper()
		v, err := scope.PostFor(t.Context(), f, repo, number, head, facts)
		if err != nil || len(f.posted) != 1 || f.posted[0].State != v.State {
			t.Fatalf("PostFor = %+v, %v, posted %+v; want one status", v, err, f.posted)
		}
		return v, f.posted[0].Description
	}
	for _, file := range []string{".github/workflows/ci.yml", "Makefile", ".golangci.yaml", "scripts/check-x.sh", "scripts/ci-x.sh",
		"scripts/verify-x.sh", ".claude/settings.json", "secrets/x.yaml", "web/.env.prod"} {
		t.Run("SC-65_"+file+"_stays_held", func(t *testing.T) {
			v, desc := post(t, &patchForge{fakeForge: fakeForge{files: []string{readme, file}}}, facts)
			if v.State != forge.StatusFailure || desc != scope.DescriptionOutside+file {
				t.Errorf("status %s %q, want a failure naming only %s", v.State, desc, file)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		patches []forge.FilePatch
		want    forge.StatusState
	}{
		{"SC-35_a_loosened_shared_path_fails", []forge.FilePatch{looserBaseline}, forge.StatusFailure},
		{"SC-35_a_shared_path_without_a_patch_fails", nil, forge.StatusFailure},
		{"SC-34_a_tightened_shared_path_passes", []forge.FilePatch{tighterBaseline}, forge.StatusSuccess},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, desc := post(t, &patchForge{fakeForge: fakeForge{files: []string{baselineFile}}, patches: tc.patches}, facts)
			if v.State != tc.want {
				t.Errorf("status %s %q, want %s", v.State, desc, tc.want)
			}
		})
	}
	moved := func(from string) *patchForge {
		return &patchForge{fakeForge: fakeForge{files: []string{internalDir + aGo}},
			patches: []forge.FilePatch{{Path: internalDir + aGo, From: from}}}
	}
	t.Run("SC-62_a_file_moved_into_the_area_counts_by_its_old_name", func(t *testing.T) {
		v, desc := post(t, moved(outsideDoc), facts)
		if d := cmp.Diff([]string{outsideDoc}, v.Outside); d != "" || v.State != forge.StatusSuccess ||
			desc != fmt.Sprintf(scope.DescriptionAdvised, 1) {
			t.Errorf("status %s %q, want success with the old name (-want +got):\n%s", v.State, desc, d)
		}
	})
	t.Run("SC-65_a_protected_file_moved_into_the_area_is_held", func(t *testing.T) {
		if v, desc := post(t, moved("Makefile"), facts); v.State != forge.StatusFailure {
			t.Errorf("status %s %q, want a failure", v.State, desc)
		}
	})
	t.Run("SC-62_enforce_reads_a_moved_file_as_before", func(t *testing.T) {
		enforced := facts
		enforced.Advisory = false
		if v, desc := post(t, moved(outsideDoc), enforced); v.State != forge.StatusSuccess || desc != scope.DescriptionInside {
			t.Errorf("status %s %q, want %q", v.State, desc, scope.DescriptionInside)
		}
	})
	t.Run("SC-62_an_unreadable_diff_is_an_error_and_posts_nothing", func(t *testing.T) {
		f := moved(outsideDoc)
		f.err = errForge
		if v, err := scope.PostFor(t.Context(), f, repo, number, head, facts); !errors.Is(err, errForge) || len(f.posted) != 0 {
			t.Errorf("PostFor = %+v, %v with %d posts; want the forge error and none", v, err, len(f.posted))
		}
	})
}
