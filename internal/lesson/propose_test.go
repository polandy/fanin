package lesson_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/lesson"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

const (
	proposeProject = "p"
	proposeRule    = "gofmt"
)

func promote(t *testing.T, st *store.Store) error {
	t.Helper()
	q := config.Quality{PromoteAfter: 2, AutoTaskLimit: 3, LessonDecayWeeks: 8, LessonBudgetBytes: 2048}
	hit := model.LessonHit{Rule: proposeRule, Text: "run gofmt", Layer: model.LayerCheck, Source: "review:a"}
	return st.Transition(t.Context(), func(ctx context.Context, tx *store.Tx) error {
		return lesson.Record(ctx, tx, proposeProject, q, week, []model.LessonHit{hit, hit})
	})
}

// see SCENARIOS QL-42
func TestProposalIsALearnRow(t *testing.T) {
	t.Run("QL-42_a_promoted_lesson_creates_a_high_priority_task_with_one_learn_row", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(now))
		if err := promote(t, st); err != nil {
			t.Fatal(err)
		}
		tasks, err := st.ProjectTasks(t.Context(), proposeProject)
		if err != nil || len(tasks) != 1 {
			t.Fatalf("tasks = %+v, %v; want one", tasks, err)
		}
		if tasks[0].Priority != model.PriorityHigh {
			t.Errorf("priority = %q, want high", tasks[0].Priority)
		}
		rows, err := st.LearnOf(t.Context(), proposeProject, model.ReviewRuleCause(proposeRule))
		if err != nil {
			t.Fatal(err)
		}
		want := []model.LearnRow{{LearnTask: model.LearnTask{TaskID: tasks[0].ID, Project: proposeProject,
			Cause: "review:" + proposeRule, Count: 2, Threshold: 2, Window: week, CreatedAt: now,
			Kind: model.LearnCheck}, State: model.TaskQueued}}
		if diff := cmp.Diff(want, rows); diff != "" {
			t.Errorf("learn rows (-want +got):\n%s", diff)
		}
	})
	t.Run("QL-42_a_failed_row_write_creates_no_task", func(t *testing.T) {
		path := storetest.Path(t)
		db, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `CREATE TRIGGER no_learn BEFORE INSERT ON learn_tasks
			BEGIN SELECT RAISE(ABORT, 'no learn row'); END`); err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		st := storetest.OpenFile(t, path, clock.NewManual(now), nil)
		if err := promote(t, st); err == nil {
			t.Fatal("Record = nil, want the failed learn row")
		}
		tasks, err := st.ProjectTasks(t.Context(), proposeProject)
		if err != nil || len(tasks) != 0 {
			t.Errorf("tasks = %+v, %v; want none", tasks, err)
		}
	})
}
