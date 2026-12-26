package owner

import (
	"context"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

func TestStuckParkedOnCIHold(t *testing.T) {
	ctx := context.Background()
	park := func(t *testing.T, e *env, key string, hold bool) {
		t.Helper()
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			if err := tx.CreateTask(ctx, model.Task{ID: fixTask, Project: proj, Title: fixTitle,
				Shape: model.ShapePR}); err != nil {
				return err
			}
			if hold {
				if _, err := tx.SetHold(ctx, model.Hold{Project: proj, Kind: model.HoldCI, Reason: "red",
					FixTask: fixTask}); err != nil {
					return err
				}
			}
			if err := tx.AddSuspectWait(ctx, proj, key, taskID); err != nil {
				return err
			}
			return tx.SetTaskState(ctx, taskID, model.TaskPaused, "parked on ci hold h1 until fix fix merges")
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(t *testing.T, key string, hold, want bool) {
		t.Helper()
		e := newEnv(t)
		park(t, e, key, hold)
		asked, err := e.svc.AskStuck(ctx, taskID, model.StopOther)
		if err != nil || asked != want {
			t.Errorf("AskStuck = %v %v, want asked=%v", asked, err, want)
		}
	}
	t.Run("GH-72_a_task_parked_on_a_ci_hold_asks_no_question", func(t *testing.T) {
		check(t, model.HoldCheckKey+"build", true, false)
	})
	t.Run("GH-72_a_task_parked_on_a_test_still_asks", func(t *testing.T) { check(t, "TestX", true, true) })
	t.Run("GH-72_a_check_wait_without_a_ci_hold_still_asks", func(t *testing.T) {
		check(t, model.HoldCheckKey+"build", false, true)
	})
}
