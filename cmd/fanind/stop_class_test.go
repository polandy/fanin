package main

import (
	"context"
	"testing"
	"time"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

// TestStopClassOfAU40: see SCENARIOS AU-40. The class stamped on a question is the class table's, with the guard
// paths of the task's project.
func TestStopClassOfAU40(t *testing.T) {
	of := stopClassOf(config.NewLive(config.Config{Projects: []config.Project{
		{Name: "p", ScopeSharedPaths: []string{"shared.txt"}, Quality: &config.Quality{GuardPaths: []string{"guard/**"}}},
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
		{"shared_scope", widen("shared.txt"), model.StopClassGuard},
	} {
		t.Run("AU-40_"+tc.name, func(t *testing.T) {
			if got := of(tc.q, model.Task{Project: "p"}); got != tc.want {
				t.Errorf("class = %s, want %s", got, tc.want)
			}
		})
	}
}

// TestStoreOptionsAU40: see SCENARIOS AU-40. A store opened as fanind opens it stamps the class on a question.
func TestStoreOptionsAU40(t *testing.T) {
	ctx := context.Background()
	path := storetest.Path(t)
	live := config.NewLive(config.Config{Projects: []config.Project{{Name: "p"}}})
	st := storetest.OpenFile(t, path, clock.NewManual(time.Unix(0, 0)), nil, storeOptions(path, live)...)
	err := st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := tx.CreateTask(ctx, model.Task{ID: "t1", Project: "p", Title: "x", Shape: model.ShapePR}); err != nil {
			return err
		}
		_, err := tx.AskQuestion(ctx, model.OwnerQuestion{TaskID: "t1", Question: "which key?", Cause: model.StopSecret,
			Options: []model.Option{{Label: "a"}, {Label: "b"}}})
		return err
	})
	if err != nil {
		t.Fatalf("ask: %v", err)
	}
	evs, err := st.TaskEventsOfType(ctx, "t1", model.EventQuestionAsked)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Attrs[model.AttrClass] != string(model.StopClassSecret) {
		t.Errorf("question_asked = %+v, want one with class %s", evs, model.StopClassSecret)
	}
}
