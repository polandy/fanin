package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/polandy/fanin/internal/model"
)

func TestCounts(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "one", "two")

	t.Run("OB-2_tasks_per_project_and_state", func(t *testing.T) {
		got, err := s.TaskCounts(ctx)
		if err != nil {
			t.Fatalf("TaskCounts: %v", err)
		}
		want := []Count{{Project: project, Key: string(model.TaskQueued), N: 2}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("TaskCounts mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-2_runs_and_events", func(t *testing.T) {
		if got, err := s.RunCounts(ctx); err != nil || len(got) != 0 {
			t.Errorf("RunCounts = %v, %v; want none", got, err)
		}
		got, err := s.EventCounts(ctx)
		if err != nil || len(got) == 0 {
			t.Errorf("EventCounts = %v, %v; want the task_created events", got, err)
		}
	})

	t.Run("OB-5_nudges_per_run_and_template", func(t *testing.T) {
		const fix, rev, one = "nudge-fix", "nudge-review", model.TaskID("one")
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			for _, ev := range []model.Event{
				{Type: model.EventWorkerNudged, Project: project, TaskID: one, RunID: "r1", Detail: fix},
				{Type: model.EventWorkerNudged, Project: project, TaskID: one, RunID: "r1", Detail: fix},
				{Type: model.EventWorkerNudged, Project: project, TaskID: one, RunID: "r2", Detail: rev},
				{Type: model.EventProgress, Project: project, TaskID: one, RunID: "r1", Detail: fix},
				{Type: model.EventWorkerNudged, Project: project, TaskID: "two", RunID: "r3", Detail: fix},
			} {
				if _, err := tx.AppendEvent(ctx, ev); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		got, err := s.NudgeCounts(ctx, one)
		if err != nil {
			t.Fatalf("NudgeCounts: %v", err)
		}
		want := map[model.RunID]map[string]int{"r1": {fix: 2}, "r2": {rev: 1}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("NudgeCounts mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("OB-1_closed_store_is_an_error", func(t *testing.T) {
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		for name, fn := range map[string]func(context.Context) ([]Count, error){
			"tasks": s.TaskCounts, "runs": s.RunCounts, "events": s.EventCounts,
		} {
			if _, err := fn(ctx); err == nil {
				t.Errorf("%s: a closed store gave counts, want an error", name)
			}
		}
		if _, err := s.NudgeCounts(ctx, "one"); err == nil {
			t.Error("nudges: a closed store gave counts, want an error")
		}
	})
}

// see SCENARIOS QL-15
func TestFindingCounts(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	createTasks(t, s, "one")
	add := func(typ model.EventType, detail string) model.Event {
		return model.Event{Type: typ, Project: project, TaskID: "one", Detail: detail}
	}
	err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		for _, ev := range []model.Event{
			add(model.EventReviewFinding, `{"rule":"r1","layer":"check","path":"a.go","severity":"major"}`),
			add(model.EventReviewFinding, `{"rule":"r1","layer":"check","path":"b.go","severity":"minor"}`),
			add(model.EventReviewFinding, `{"rule":"r1","layer":"human","path":"b.go","severity":"minor"}`),
			add(model.EventReviewPosted, `{"rule":"r9","layer":"check"}`),
		} {
			if _, err := tx.AppendEvent(ctx, ev); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Transition: %v", err)
	}

	t.Run("QL-15_findings_per_project_rule_and_layer", func(t *testing.T) {
		got, err := s.FindingCounts(ctx)
		if err != nil {
			t.Fatalf("FindingCounts: %v", err)
		}
		want := []FindingCount{{Project: project, Rule: "r1", Layer: "check", N: 2},
			{Project: project, Rule: "r1", Layer: "human", N: 1}}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("FindingCounts (-want +got):\n%s", diff)
		}
	})

	t.Run("QL-15_an_unreadable_finding_event_is_an_error", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "one")
		err := s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
			_, err := tx.AppendEvent(ctx, add(model.EventReviewFinding, "not json"))
			return err
		})
		if err != nil {
			t.Fatalf("Transition: %v", err)
		}
		if got, err := s.FindingCounts(ctx); err == nil {
			t.Errorf("FindingCounts = %v, nil; want an error", got)
		}
	})
}
