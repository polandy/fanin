package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestPlans(t *testing.T) {
	t.Run("PL-4_the_latest_plan_revision_reads_back", func(t *testing.T) {
		s, clk := newStore(t)
		ctx := context.Background()
		createTasks(t, s, "p1")
		if _, err := s.LatestPlan(ctx, "p1"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("LatestPlan before any = %v, want ErrNotFound", err)
		}
		first := Plan{TaskID: "p1", Revision: 1, JSON: `{"mode":"review"}`, QuestionID: "q1"}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddPlan(ctx, first) })
		clk.Advance(time.Minute)
		second := Plan{TaskID: "p1", Revision: 2, JSON: `{"mode":"options"}`, Feedback: "fewer", QuestionID: "q2"}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddPlan(ctx, second) })

		got, err := s.LatestPlan(ctx, "p1")
		if err != nil {
			t.Fatal(err)
		}
		second.CreatedAt = t0.Add(time.Minute)
		if d := cmp.Diff(second, got); d != "" {
			t.Errorf("latest plan (-want +got):\n%s", d)
		}
	})

	t.Run("PL-4_a_repeated_or_incomplete_revision_is_refused", func(t *testing.T) {
		s, _ := newStore(t)
		createTasks(t, s, "p1")
		ok := Plan{TaskID: "p1", Revision: 1, JSON: "{}", QuestionID: "q1"}
		mustTx(t, s, func(ctx context.Context, tx *Tx) error { return tx.AddPlan(ctx, ok) })
		for name, p := range map[string]Plan{
			"repeated":    ok,
			"no_question": {TaskID: "p1", Revision: 2, JSON: "{}"},
			"revision_0":  {TaskID: "p1", JSON: "{}", QuestionID: "q"},
			"no_task_row": {TaskID: "ghost", Revision: 1, JSON: "{}", QuestionID: "q"},
		} {
			t.Run(name, func(t *testing.T) {
				err := s.Transition(context.Background(), func(ctx context.Context, tx *Tx) error { return tx.AddPlan(ctx, p) })
				if err == nil {
					t.Errorf("AddPlan(%+v) = nil, want an error", p)
				}
			})
		}
	})
}
