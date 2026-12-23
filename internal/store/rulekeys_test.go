package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
	"github.com/polandy/fanin/internal/storetest"
)

var keyNow = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// addFinding appends one review_finding event of task in project.
func addFinding(t *testing.T, st *store.Store, project string, task int, at time.Time, detail string) {
	t.Helper()
	err := st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventReviewFinding, Project: project,
			TaskID: model.TaskID(fmt.Sprintf("t%d", task)), At: at, Detail: detail})
		return err
	})
	if err != nil {
		t.Fatalf("add finding: %v", err)
	}
}

func finding(rule string, layer model.Layer) string {
	return fmt.Sprintf(`{"rule":%q,"layer":%q,"path":"a.go","severity":"minor"}`, rule, layer)
}

// see SCENARIOS LR-21
func TestLRKnownKeysTop40(t *testing.T) {
	since := keyNow.Add(-28 * 24 * time.Hour)
	t.Run("LR-21_the_40_keys_with_most_distinct_tasks_ties_by_key", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(keyNow))
		var want []store.RuleKey
		for i := range 45 {
			// k00 to k44: two keys share each count, the later pairs have fewer tasks.
			key, tasks := fmt.Sprintf("k%02d", i), 23-i/2
			for task := range tasks {
				addFinding(t, st, "alpha", task, keyNow, finding(key, model.AllLayers[0]))
			}
			if i < 40 {
				want = append(want, store.RuleKey{Key: key, Layer: model.AllLayers[0], Tasks: tasks})
			}
		}
		got, err := st.RuleKeys(context.Background(), "alpha", since, 40)
		if err != nil {
			t.Fatalf("RuleKeys: %v", err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("keys (-want +got):\n%s", diff)
		}
	})
	t.Run("LR-21_a_task_counts_once_and_old_or_foreign_findings_not_at_all", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(keyNow))
		first, last := model.AllLayers[0], model.AllLayers[1]
		for range 3 {
			addFinding(t, st, "alpha", 1, keyNow, finding("repeated", first))
		}
		addFinding(t, st, "alpha", 1, since, finding("twice", first))
		addFinding(t, st, "alpha", 2, keyNow, finding("twice", last))
		addFinding(t, st, "alpha", 3, since.Add(-time.Second), finding("old", first))
		addFinding(t, st, "beta", 4, keyNow, finding("foreign", first))
		got, err := st.RuleKeys(context.Background(), "alpha", since, 40)
		if err != nil {
			t.Fatalf("RuleKeys: %v", err)
		}
		want := []store.RuleKey{{Key: "twice", Layer: last, Tasks: 2}, {Key: "repeated", Layer: first, Tasks: 1}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("keys (-want +got):\n%s", diff)
		}
	})
	t.Run("LR-22_a_detail_that_is_no_finding_is_an_error", func(t *testing.T) {
		st := storetest.Open(t, clock.NewManual(keyNow))
		addFinding(t, st, "alpha", 1, keyNow, "no json")
		if got, err := st.RuleKeys(context.Background(), "alpha", since, 40); err == nil {
			t.Errorf("RuleKeys = %v, nil; want an error", got)
		}
	})
}
