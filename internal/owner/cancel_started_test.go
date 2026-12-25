package owner

import (
	"context"
	"slices"
	"testing"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// startedEnv has the queued tasks t2 and replID, and t3, which waits for the start of t2.
func startedEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	e.queue(t, map[model.TaskID][]model.TaskID{"t2": nil, replID: nil})
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.CreateTask(ctx, model.Task{ID: "t3", Project: proj, Title: "t3", Shape: model.ShapePR,
			After: []model.TaskID{"t2"}, AfterStarted: []model.TaskID{"t2"}})
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestCancelMovesStartedWait(t *testing.T) {
	ctx := context.Background()
	start := func(t *testing.T, e *env, id model.TaskID) {
		t.Helper()
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, id, model.TaskRunning, "")
		}); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("CH-96_a_wait_for_a_start_follows_the_replacement_at_its_level", func(t *testing.T) {
		e := startedEnv(t)
		if err := e.svc.Cancel(ctx, "t2", replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		want := []model.TaskID{replID}
		if got := e.task(t, "t3"); !slices.Equal(got.After, want) || !slices.Equal(got.AfterStarted, want) {
			t.Errorf("waits of t3 = %v, started %v; want %v at the started level", got.After, got.AfterStarted, want)
		}
		start(t, e, replID)
		if got := e.task(t, "t3"); len(got.After) != 0 {
			t.Errorf("waits of t3 = %v after the replacement started; want none", got.After)
		}
	})
	t.Run("CH-96_a_cancel_without_a_replacement_drops_the_wait_as_at_the_merged_level", func(t *testing.T) {
		e := startedEnv(t)
		if err := e.svc.Cancel(ctx, "t2", "", cancelWhy); err != nil {
			t.Fatal(err)
		}
		ready, err := e.st.Ready(ctx, proj)
		if err != nil || !slices.ContainsFunc(ready, func(r model.Task) bool { return r.ID == "t3" }) {
			t.Errorf("ready = %+v, %v; want t3", ready, err)
		}
		ev, err := e.st.LatestEventsOf(ctx, model.EventTaskReleased, []model.TaskID{"t3"})
		if err != nil || ev["t3"].Detail != droppedDetail([]string{"t2"}) {
			t.Errorf("task_released of t3 = %+v, %v; want the drop of the canceled t2", ev["t3"], err)
		}
	})
	t.Run("CH-96_a_replacement_that_runs_already_frees_the_waiter", func(t *testing.T) {
		e := startedEnv(t)
		start(t, e, replID)
		if err := e.svc.Cancel(ctx, "t2", replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, "t3"); len(got.After) != 0 || got.State != model.TaskQueued {
			t.Errorf("t3 = %s after %v; want it queued without a wait", got.State, got.After)
		}
	})
	t.Run("CH-97_a_failed_task_that_started_strands_nobody", func(t *testing.T) {
		e := startedEnv(t)
		start(t, e, "t2")
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskState(ctx, "t2", model.TaskFailed, "")
		}); err != nil {
			t.Fatal(err)
		}
		if asked, err := e.svc.AskStuck(ctx, "t2", model.StopOther); err != nil || !asked {
			t.Fatalf("AskStuck(t2) = %v, %v; want the question on the failed task", asked, err)
		}
		if asked, err := e.svc.AskStuck(ctx, "t3", model.StopOther); err != nil || asked {
			t.Errorf("AskStuck(t3) = %v, %v; want no question", asked, err)
		}
	})
}
