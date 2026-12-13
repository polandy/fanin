package owner

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/safego"
	"github.com/polandy/fanin/internal/store"
)

// order lists alpha's queued and paused tasks in rank order.
func (e *env) order(t *testing.T) []model.TaskID {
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

// queueMore adds the queued tasks q4 and q5 of alpha after queueTasks' q1..q3.
func (e *env) queueMore(t *testing.T) {
	t.Helper()
	e.queueTasks(t)
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		for _, id := range []model.TaskID{"q4", "q5"} {
			if err := tx.CreateTask(ctx, model.Task{ID: id, Project: proj, Title: string(id), Shape: model.ShapePR}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func (e *env) start(t *testing.T, id model.TaskID) {
	t.Helper()
	if err := e.st.Transition(context.Background(), func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, id, model.TaskRunning, "")
	}); err != nil {
		t.Fatal(err)
	}
}

func move(id model.TaskID, place model.Placement, ref model.TaskID) model.QueueOp {
	return model.QueueOp{Task: id, Place: place, Ref: ref}
}

func TestQueueBatch(t *testing.T) {
	ctx := context.Background()

	t.Run("OA-60_a_chain_moves_as_one_block_and_undo_restores_the_order", func(t *testing.T) {
		e := newEnv(t)
		e.queueMore(t)
		was := e.order(t)
		res, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: []model.QueueOp{
			move("q4", model.PlaceTop, ""), move("q5", model.PlaceAfter, "q4"),
		}})
		if err != nil {
			t.Fatal(err)
		}
		if d := cmp.Diff([]model.TaskID{"q4", "q5", "q1", "q2", "q3"}, e.order(t)); d != "" {
			t.Errorf("order after the batch (-want +got):\n%s", d)
		}
		rev, err := e.st.QueueRevision(ctx, proj)
		if err != nil {
			t.Fatal(err)
		}
		if res.Revision != rev || res.Undo.Revision != rev {
			t.Errorf("revision %d, undo revision %d, want the store's %d", res.Revision, res.Undo.Revision, rev)
		}
		if got := len(e.events(t, model.EventTaskMoved)); got != 2 {
			t.Errorf("task_moved events = %d, want one per op", got)
		}
		if _, err := e.svc.QueueBatch(ctx, proj, res.Undo); err != nil {
			t.Fatalf("undo: %v", err)
		}
		if d := cmp.Diff(was, e.order(t)); d != "" {
			t.Errorf("order after undo (-want +got):\n%s", d)
		}
	})

	t.Run("OA-60_a_priority_change_and_a_move_undo_together", func(t *testing.T) {
		e := newEnv(t)
		e.queueMore(t)
		was := e.order(t)
		res, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: []model.QueueOp{
			{Task: "q3", Priority: model.PriorityHigh}, move("q3", model.PlaceBefore, "q1"), move("q1", model.PlaceBottom, ""),
		}})
		if err != nil {
			t.Fatal(err)
		}
		if got := e.task(t, "q3").Priority; got != model.PriorityHigh {
			t.Errorf("q3 priority %q, want high", got)
		}
		if _, err := e.svc.QueueBatch(ctx, proj, res.Undo); err != nil {
			t.Fatalf("undo: %v", err)
		}
		if got := e.task(t, "q3").Priority; got != model.PriorityNormal {
			t.Errorf("q3 priority after undo %q, want normal", got)
		}
		if d := cmp.Diff(was, e.order(t)); d != "" {
			t.Errorf("order after undo (-want +got):\n%s", d)
		}
	})

	t.Run("OA-60_undo_is_refused_when_the_queue_changed_in_between", func(t *testing.T) {
		e := newEnv(t)
		e.queueMore(t)
		res, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: []model.QueueOp{move("q5", model.PlaceTop, "")}})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.svc.MoveTask(ctx, "q2", model.PlaceTop, ""); err != nil {
			t.Fatal(err)
		}
		was := e.order(t)
		if _, err := e.svc.QueueBatch(ctx, proj, res.Undo); !errors.Is(err, ErrQueueChanged) {
			t.Fatalf("undo = %v, want ErrQueueChanged", err)
		}
		if d := cmp.Diff(was, e.order(t)); d != "" {
			t.Errorf("a refused undo changed the order (-want +got):\n%s", d)
		}
	})

	for _, tc := range []struct {
		name string
		ops  []model.QueueOp
		want error
	}{
		{"OA-60_an_empty_batch_is_refused", nil, ErrInvalidBatch},
		{"OA-60_an_op_with_neither_priority_nor_place_is_refused", []model.QueueOp{{Task: "q1"}}, ErrInvalidBatch},
		{"OA-60_a_task_of_another_project_is_refused", []model.QueueOp{move("q1", model.PlaceTop, ""), move("o1", model.PlaceTop, "")}, ErrCrossProject},
		{"OA-60_a_running_task_refuses_the_whole_batch", []model.QueueOp{move("q2", model.PlaceTop, ""), move(taskID, model.PlaceBottom, "")}, ErrNotMovable},
		{"OA-60_low_priority_is_accepted_but_an_unknown_one_is_not", []model.QueueOp{{Task: "q1", Priority: "urgent"}}, ErrInvalidPriority},
		{"OA-60_a_bad_placement_is_refused", []model.QueueOp{move("q1", model.PlaceBefore, "")}, ErrInvalidPlacement},
		{"OA-60_an_unknown_task_is_not_found", []model.QueueOp{move(unknown, model.PlaceTop, "")}, store.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.queueTasks(t)
			was := e.order(t)
			if _, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: tc.ops}); !errors.Is(err, tc.want) {
				t.Errorf("QueueBatch = %v, want %v", err, tc.want)
			}
			if d := cmp.Diff(was, e.order(t)); d != "" {
				t.Errorf("a refused batch changed the order (-want +got):\n%s", d)
			}
			if got := e.events(t, model.EventTaskMoved); len(got) != 0 {
				t.Errorf("task_moved events %v, want none", got)
			}
		})
	}

	t.Run("OA-60_too_many_ops_are_refused", func(t *testing.T) {
		e := newEnv(t)
		e.queueTasks(t)
		ops := slices.Repeat([]model.QueueOp{move("q1", model.PlaceTop, "")}, model.MaxQueueBatchOps+1)
		if _, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: ops}); !errors.Is(err, ErrInvalidBatch) {
			t.Errorf("QueueBatch = %v, want ErrInvalidBatch", err)
		}
	})
}

func TestQueueBatchRace(t *testing.T) {
	ctx := context.Background()

	t.Run("OA-61_a_task_that_started_before_the_batch_refuses_it_whole", func(t *testing.T) {
		e := newEnv(t)
		e.queueMore(t)
		e.start(t, "q5")
		was := e.order(t)
		if _, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: []model.QueueOp{
			move("q4", model.PlaceTop, ""), move("q5", model.PlaceAfter, "q4"),
		}}); !errors.Is(err, ErrNotMovable) {
			t.Fatalf("QueueBatch = %v, want ErrNotMovable", err)
		}
		if d := cmp.Diff(was, e.order(t)); d != "" {
			t.Errorf("the first op stayed applied (-want +got):\n%s", d)
		}
	})

	t.Run("OA-61_a_spawn_mid_batch_waits_for_the_commit_and_undo_is_refused", func(t *testing.T) {
		e := newEnv(t)
		e.queueMore(t)
		spawned := make(chan error, 1)
		asked := make(chan struct{})
		e.svc.batchStep = func(i int) {
			if i != 0 {
				return
			}
			safego.Go(ctx, slog.Default(), func(ctx context.Context) {
				close(asked)
				spawned <- e.st.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
					return tx.SetTaskState(ctx, "q5", model.TaskRunning, "")
				})
			})
			<-asked
		}
		res, err := e.svc.QueueBatch(ctx, proj, model.QueueBatch{Ops: []model.QueueOp{
			move("q4", model.PlaceTop, ""), move("q5", model.PlaceAfter, "q4"),
		}})
		if err != nil {
			t.Fatalf("QueueBatch = %v; the spawn must wait for the batch, not fail it", err)
		}
		if err := <-spawned; err != nil {
			t.Fatalf("spawn: %v", err)
		}
		if got := e.task(t, "q5").State; got != model.TaskRunning {
			t.Errorf("q5 state %q, want running", got)
		}
		if d := cmp.Diff([]model.TaskID{"q4", "q1", "q2", "q3"}, e.order(t)); d != "" {
			t.Errorf("order (-want +got):\n%s", d)
		}
		e.svc.batchStep = nil
		if _, err := e.svc.QueueBatch(ctx, proj, res.Undo); !errors.Is(err, ErrQueueChanged) {
			t.Errorf("undo after the spawn = %v, want ErrQueueChanged", err)
		}
	})
}
