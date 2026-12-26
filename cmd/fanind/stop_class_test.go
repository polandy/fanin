package main

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// TestStopClassOfAU40: see SCENARIOS AU-40. The class stamped on a question is the class table's, with the guard
// paths of the task's project.
func TestStopClassOfAU40(t *testing.T) {
	of := stopClassOf(config.NewLive(config.Config{Projects: []config.Project{
		{Name: "p", Quality: &config.Quality{GuardPaths: []string{"guard/**"}}},
	}}))
	widen := func(path string) model.OwnerQuestion {
		return model.OwnerQuestion{Kind: model.QuestionScope, Cause: model.StopScope, WidenPaths: []string{path}}
	}
	for _, tc := range []struct {
		name string
		q    model.OwnerQuestion
		want model.StopClass
	}{
		{"secret", model.OwnerQuestion{Cause: model.StopSecret}, model.StopClassSecret},
		{"safe_scope", widen("docs/a.md"), model.StopClassScope},
		{"guarded_scope", widen("guard/a.sh"), model.StopClassGuard},
	} {
		t.Run("AU-40_"+tc.name, func(t *testing.T) {
			if got := of(tc.q, model.Task{Project: "p"}); got != tc.want {
				t.Errorf("class = %s, want %s", got, tc.want)
			}
		})
	}
}
