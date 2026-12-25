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
