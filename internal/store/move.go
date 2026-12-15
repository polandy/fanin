package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// movable are the states of a task the owner can move in the queue.
var movable = []model.TaskState{model.TaskQueued, model.TaskPaused}

// MoveTask sets the rank of task id to the midpoint between its new neighbours among the queued and paused tasks
// of its project; with no gap left it renumbers the project's ranks first. The caller checks the rules and logs
// task_moved (see SCENARIOS OA-55).
func (t *Tx) MoveTask(ctx context.Context, id model.TaskID, place model.Placement, ref model.TaskID) error {
	if _, err := model.ParsePlacement(string(place)); err != nil {
		return fmt.Errorf("%w: task %q: %w", ErrInvalid, id, err)
	}
	if place.NeedsRef() == (ref == "") || ref == id {
		return fmt.Errorf("%w: task %q: placement %q with reference %q; before and after need another task, top and bottom none",
			ErrInvalid, id, place, ref)
	}
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	if ref != "" {
		if _, err := readTask(ctx, t.tx, ref); err != nil {
			return err
		}
	}
	for range 2 {
		queue, err := t.queueRanks(ctx, task.Project, id)
		if err != nil {
			return err
		}
		if rank, ok := midRank(queue, place, ref); ok {
			return t.setRank(ctx, id, rank)
		}
		if err := t.renumber(ctx, task.Project); err != nil {
			return err
		}
	}
	return fmt.Errorf("store: no rank gap for task %q after renumbering project %q; this is a bug", id, task.Project)
}

// midRank returns the rank between the neighbours place names in queue (without the moved task); false when no
// whole rank lies strictly between them.
func midRank(queue []model.Task, place model.Placement, ref model.TaskID) (int64, bool) {
	var lo, hi int64
	switch place {
	case model.PlaceTop:
		hi = model.RankGap
		if len(queue) > 0 {
			hi = queue[0].Rank
		}
	case model.PlaceBottom:
		if len(queue) > 0 {
			lo = queue[len(queue)-1].Rank
		}
		return lo + model.RankGap, true
	default:
		i := slices.IndexFunc(queue, func(q model.Task) bool { return q.ID == ref })
		if i < 0 {
			return 0, false
		}
		if place == model.PlaceAfter {
			i++
		}
		if i > 0 {
			lo = queue[i-1].Rank
		}
		if i == len(queue) {
			return lo + model.RankGap, true
		}
		hi = queue[i].Rank
	}
	if hi-lo < 2 {
		return 0, false
	}
	return lo + (hi-lo)/2, true
}

// queueRanks lists the movable tasks of project except skip in rank order.
func (t *Tx) queueRanks(ctx context.Context, project string, skip model.TaskID) ([]model.Task, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT id, rank FROM tasks WHERE project = ? AND state IN (?, ?) AND id != ?
		ORDER BY rank, id`, project, string(movable[0]), string(movable[1]), string(skip))
	if err != nil {
		return nil, fmt.Errorf("store: read the queue of project %q: %w", project, err)
	}
	return scanAll(rows, func(sc scanner) (model.Task, error) {
		var q model.Task
		var id string
		err := sc.Scan(&id, &q.Rank)
		q.ID = model.TaskID(id)
		return q, err
	})
}

// SetTaskRank sets the rank of task id; a replacement takes the place of the task it replaces (SCENARIOS OA-67).
func (t *Tx) SetTaskRank(ctx context.Context, id model.TaskID, rank int64) error {
	return t.setRank(ctx, id, rank)
}

func (t *Tx) setRank(ctx context.Context, id model.TaskID, rank int64) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET rank = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
		rank, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set rank of task %q: %w", id, err)
	}
	return nil
}

// renumber gives every task of project a rank in gap spacing, in its current order; the other writes of the
// transaction roll back with it on an error.
func (t *Tx) renumber(ctx context.Context, project string) error {
	rows, err := t.tx.QueryContext(ctx, `SELECT id FROM tasks WHERE project = ? ORDER BY rank, id`, project)
	if err != nil {
		return fmt.Errorf("store: read the ranks of project %q: %w", project, err)
	}
	ids, err := scanAll(rows, func(sc scanner) (string, error) {
		var id string
		return id, sc.Scan(&id)
	})
	if err != nil {
		return fmt.Errorf("store: read the ranks of project %q: %w", project, err)
	}
	for i, id := range ids {
		if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET rank = ? WHERE id = ? AND rank != ?`,
			int64(i+1)*model.RankGap, id, int64(i+1)*model.RankGap); err != nil {
			return fmt.Errorf("store: renumber task %q of project %q: %w", id, project, err)
		}
	}
	return nil
}
