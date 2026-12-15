package owner

import (
	"context"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// rankedQueue creates t2 (waits on t1) and t3 (no wait) behind t1, then the replacement t5 at the end.
func (e *env) rankedQueue(t *testing.T) {
	t.Helper()
	e.queue(t, map[model.TaskID][]model.TaskID{"t2": {taskID}, "t3": nil, replID: nil})
}

func (e *env) queueOrder(t *testing.T) []model.TaskID {
	t.Helper()
	var ids []model.TaskID
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		var err error
		ids, err = tx.QueueOrder(ctx, proj)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return ids
}

// see SCENARIOS OA-67
func TestReplacementInheritsRank(t *testing.T) {
	ctx := context.Background()
	t.Run("OA-67_the_replacement_takes_the_rank_of_the_replaced_task_and_the_dependents_stay_behind_it", func(t *testing.T) {
		e := newEnv(t)
		e.rankedQueue(t)
		old := e.task(t, taskID).Rank
		if err := e.svc.Cancel(ctx, taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, replID).Rank; got != old {
			t.Errorf("replacement rank = %d, want the replaced task's %d", got, old)
		}
		if d := cmp.Diff([]model.TaskID{replID, "t2", "t3"}, e.queueOrder(t)); d != "" {
			t.Errorf("queue order (-want +got):\n%s", d)
		}
		if d := cmp.Diff([]model.TaskID{replID}, e.task(t, "t2").After); d != "" {
			t.Errorf("after of t2 (-want +got):\n%s", d)
		}
		evs := e.events(t, model.EventTaskSuperseded)
		if len(evs) != 1 || !strings.Contains(evs[0], RankInheritedDetail) {
			t.Errorf("task_superseded events = %v, want one naming %q", evs, RankInheritedDetail)
		}
	})
	t.Run("OA-67_supersede_and_the_creation_path_inherit_the_rank_too", func(t *testing.T) {
		e := newEnv(t)
		e.rankedQueue(t)
		old := e.task(t, taskID).Rank
		e.setState(t, taskID, model.TaskFailed)
		if err := e.supersedeTx(taskID, replID); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, replID).Rank; got != old {
			t.Errorf("replacement rank = %d, want %d", got, old)
		}
	})
	t.Run("OA-67_a_replaced_task_without_a_rank_leaves_the_append_place_and_says_so", func(t *testing.T) {
		e := newEnv(t)
		e.rankedQueue(t)
		appended := e.task(t, replID).Rank
		if err := e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			return tx.SetTaskRank(ctx, taskID, 0)
		}); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.Cancel(ctx, taskID, replID, cancelWhy); err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, replID).Rank; got != appended {
			t.Errorf("replacement rank = %d, want the append place %d", got, appended)
		}
		evs := e.events(t, model.EventTaskSuperseded)
		if len(evs) != 1 || !strings.Contains(evs[0], RankKeptDetail) {
			t.Errorf("task_superseded events = %v, want one naming %q", evs, RankKeptDetail)
		}
	})
}
