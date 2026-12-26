package owner

import (
	"context"
	"errors"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// TestStuckCause covers SCENARIOS AU-1: the stuck question carries the stop's cause, other is owner-only.
func TestStuckCause(t *testing.T) {
	cases := []struct {
		name            string
		recorded, given model.StopCause
		want            model.StopCause
	}{
		{"the_recorded_cause_wins", model.StopWorker, model.StopOther, model.StopWorker},
		{"a_stop_that_recorded_none_takes_the_callers", "", model.StopGuard, model.StopGuard},
	}
	for _, c := range cases {
		t.Run("AU-1_"+c.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
				if c.recorded == "" {
					return tx.SetTaskStateAttrs(ctx, taskID, model.TaskNeedsOwner, blockDetail, nil)
				}
				return tx.SetTaskStateCause(ctx, taskID, model.TaskNeedsOwner, c.recorded, blockDetail)
			}); err != nil {
				t.Fatal(err)
			}
			if asked, err := e.svc.AskStuck(ctx, taskID, c.given); err != nil || !asked {
				t.Fatalf("AskStuck = %t %v", asked, err)
			}
			q, err := e.st.OpenTaskQuestion(ctx, taskID)
			if err != nil || q.Cause != c.want {
				t.Fatalf("cause = %q (%v), want %q", q.Cause, err, c.want)
			}
		})
	}

	t.Run("AU-1_the_cause_other_is_never_auto_answered", func(t *testing.T) {
		e := newEnv(t)
		ctx := context.Background()
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskStateCause(ctx, taskID, model.TaskPaused, model.StopOther, blockDetail)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.AskStuck(ctx, taskID, model.StopOther); err != nil {
			t.Fatal(err)
		}
		q, err := e.st.OpenTaskQuestion(ctx, taskID)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.AutoAnswer(ctx, q.ID, BuiltinAutonomy().Limits); !errors.Is(err, ErrAutoRefused) {
			t.Fatalf("AutoAnswer = %v, want ErrAutoRefused", err)
		}
		if _, err := e.st.OpenTaskQuestion(ctx, taskID); err != nil {
			t.Errorf("the question must stay open: %v", err)
		}
	})
}
