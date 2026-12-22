package owner

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// QueueBatch applies the priority changes and moves of b to project's queue in one store transaction: every op
// applies or none does. Each op logs its task_prioritized or task_moved. A b.Revision above 0 that is not the queue's
// revision is ErrQueueChanged. The answer holds the revision the batch left and its inverse batch, guarded by that
// revision (SCENARIOS OA-61, OA-62).
func (s *Service) QueueBatch(ctx context.Context, project string, b model.QueueBatch) (model.QueueBatchResult, error) {
	if err := checkBatch(b); err != nil {
		return model.QueueBatchResult{}, fmt.Errorf("owner: queue batch of project %s: %w", project, err)
	}
	var res model.QueueBatchResult
	if err := s.store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		var err error
		res, err = s.batchTx(ctx, tx, project, b)
		return err
	}); err != nil {
		return model.QueueBatchResult{}, fmt.Errorf("owner: queue batch of project %s: %w", project, err)
	}
	return res, nil
}

func checkBatch(b model.QueueBatch) error {
	if len(b.Ops) == 0 || len(b.Ops) > model.MaxQueueBatchOps {
		return fmt.Errorf("%w: %d ops; send 1 to %d", ErrInvalidBatch, len(b.Ops), model.MaxQueueBatchOps)
	}
	for i, op := range b.Ops {
		if op.Task == "" || (op.Priority == "" && op.Place == "") {
			return fmt.Errorf("%w: op %d (task %q) names no task, priority or place; give the task and at least one",
				ErrInvalidBatch, i+1, op.Task)
		}
	}
	return nil
}

func (s *Service) batchTx(ctx context.Context, tx *store.Tx, project string, b model.QueueBatch) (model.QueueBatchResult,
	error) {
	if b.Revision > 0 {
		rev, err := tx.QueueRevision(ctx, project)
		if err != nil {
			return model.QueueBatchResult{}, err
		}
		if rev != b.Revision {
			return model.QueueBatchResult{}, fmt.Errorf("%w: revision %d, the batch was made for %d; "+
				"something else changed the queue meanwhile, so read it again and move from there",
				ErrQueueChanged, rev, b.Revision)
		}
	}
	was, err := tx.QueueOrder(ctx, project)
	if err != nil {
		return model.QueueBatchResult{}, err
	}
	lane, err := tx.LaneOrder(ctx, project)
	if err != nil {
		return model.QueueBatchResult{}, err
	}
	var undoPrio []model.QueueOp
	moved := map[model.TaskID]bool{}
	for i, op := range b.Ops {
		task, err := tx.Task(ctx, op.Task)
		if err != nil {
			return model.QueueBatchResult{}, err
		}
		if task.Project != project {
			return model.QueueBatchResult{}, fmt.Errorf("%w: task %q is in project %s, the batch is for %s; "+
				"send one batch per project", ErrCrossProject, op.Task, task.Project, project)
		}
		if op.Priority != "" {
			if op.Priority != task.Priority && !slices.ContainsFunc(undoPrio, func(u model.QueueOp) bool { return u.Task == op.Task }) {
				undoPrio = append(undoPrio, model.QueueOp{Task: op.Task, Priority: task.Priority})
			}
			if err := priorityTx(ctx, tx, op.Task, op.Priority); err != nil {
				return model.QueueBatchResult{}, err
			}
		}
		if op.Place != "" {
			if err := moveTx(ctx, tx, op.Task, op.Place, op.Ref); err != nil {
				return model.QueueBatchResult{}, err
			}
			moved[op.Task] = true
		}
		if s.batchStep != nil {
			s.batchStep(i)
		}
	}
	rev, err := tx.QueueRevision(ctx, project)
	if err != nil {
		return model.QueueBatchResult{}, err
	}
	return model.QueueBatchResult{Revision: rev,
		Undo: model.QueueBatch{Revision: rev, Ops: append(undoPrio, undoQueue(was, lane, moved)...)}}, nil
}

// undoQueue undoes the lane order first, then the rank order; a place next to a lane task is rank only (OA-61).
func undoQueue(was, lane []model.TaskID, moved map[model.TaskID]bool) []model.QueueOp {
	inLane := func(id model.TaskID) bool { return slices.Contains(lane, id) }
	ranks := undoMoves(was, moved)
	for i, op := range ranks {
		if !inLane(op.Task) && !inLane(op.Ref) {
			continue
		}
		ranks[i].Place = model.PlaceRankAfter
		if op.Ref == "" {
			ranks[i].Place = model.PlaceRankTop
		}
	}
	return append(undoMoves(lane, moved), ranks...)
}

// undoMoves puts each moved task back behind its old predecessor, in the old order, so the queue the batch left
// returns to was; the tasks it did not move kept their order among themselves.
func undoMoves(was []model.TaskID, moved map[model.TaskID]bool) []model.QueueOp {
	var ops []model.QueueOp
	for i, id := range was {
		if !moved[id] {
			continue
		}
		if i == 0 {
			ops = append(ops, model.QueueOp{Task: id, Place: model.PlaceTop})
			continue
		}
		ops = append(ops, model.QueueOp{Task: id, Place: model.PlaceAfter, Ref: was[i-1]})
	}
	return ops
}
