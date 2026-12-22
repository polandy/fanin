package store

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// ErrMixedLane is a move between a fix-lane task and a task outside the lane (SCENARIOS OA-55).
var ErrMixedLane = errors.New("store: the fix lane keeps its own order, apart from the normal queue")

// movable are the states of a task the owner can move in the queue.
var movable = []model.TaskState{model.TaskQueued, model.TaskPaused}

// MoveTask sets the rank of task id to the midpoint between its new neighbours among the queued and paused tasks
// of its project; with no gap left it renumbers the project's ranks first. A fix-lane task also takes the place in
// the lane. The caller checks the rules and logs task_moved (see SCENARIOS OA-55).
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
	if plain, ok := place.RankOnly(); ok {
		if ref != "" {
			if _, err := readTask(ctx, t.tx, ref); err != nil {
				return err
			}
		}
		return t.moveRank(ctx, task.Project, id, plain, ref)
	}
	inLane := task.FixLaneSeq != 0
	if ref != "" {
		other, err := readTask(ctx, t.tx, ref)
		if err != nil {
			return err
		}
		if inLane != (other.FixLaneSeq != 0) {
			return fmt.Errorf("%w: cannot move task %q %s task %q, only one of them is in the lane",
				ErrMixedLane, id, place, ref)
		}
	}
	if inLane {
		if err := t.moveInLane(ctx, task.Project, id, place, ref); err != nil {
			return err
		}
	}
	return t.moveRank(ctx, task.Project, id, place, ref)
}

// moveRank writes the rank of task id for its new place in the queue of project.
func (t *Tx) moveRank(ctx context.Context, project string, id model.TaskID, place model.Placement,
	ref model.TaskID) error {
	for range 2 {
		queue, err := t.queueRanks(ctx, project, id)
		if err != nil {
			return err
		}
		if rank, ok := midRank(queue, place, ref); ok {
			return t.setRank(ctx, id, rank)
		}
		if err := t.renumber(ctx, project); err != nil {
			return err
		}
	}
	return fmt.Errorf("store: no rank gap for task %q after renumbering project %q; this is a bug", id, project)
}

// LaneOrder lists the ids of project's queued and paused fix-lane tasks in lane order.
func (t *Tx) LaneOrder(ctx context.Context, project string) ([]model.TaskID, error) {
	lane, err := t.laneSeqs(ctx, project)
	if err != nil {
		return nil, err
	}
	ids := make([]model.TaskID, len(lane))
	for i, l := range lane {
		ids[i] = l.ID
	}
	return ids, nil
}

// laneSeqs lists the movable fix-lane tasks of project by their place in the lane.
func (t *Tx) laneSeqs(ctx context.Context, project string) ([]model.Task, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT id, fix_lane_seq FROM tasks WHERE project = ? AND state IN (?, ?)
		AND fix_lane_seq != 0 ORDER BY fix_lane_seq, id`, project, string(movable[0]), string(movable[1]))
	if err != nil {
		return nil, fmt.Errorf("store: read the fix lane of project %q: %w", project, err)
	}
	return scanAll(rows, func(sc scanner) (model.Task, error) {
		var l model.Task
		var id string
		err := sc.Scan(&id, &l.FixLaneSeq)
		l.ID = model.TaskID(id)
		return l, err
	})
}

// moveInLane hands the lane's existing sequence values out again so that task id takes the place asked for.
func (t *Tx) moveInLane(ctx context.Context, project string, id model.TaskID, place model.Placement,
	ref model.TaskID) error {
	lane, err := t.laneSeqs(ctx, project)
	if err != nil {
		return err
	}
	order := make([]model.TaskID, 0, len(lane))
	for _, l := range lane {
		if l.ID != id {
			order = append(order, l.ID)
		}
	}
	at := 0
	switch place {
	case model.PlaceTop:
	case model.PlaceBottom:
		at = len(order)
	default:
		if at = slices.Index(order, ref); at < 0 {
			return fmt.Errorf("%w: task %q: reference %q is not waiting in the fix lane", ErrInvalid, id, ref)
		}
		if place == model.PlaceAfter {
			at++
		}
	}
	order = slices.Insert(order, at, id)
	if len(order) != len(lane) {
		return fmt.Errorf("%w: task %q is not waiting in the fix lane", ErrInvalid, id)
	}
	changed := false
	for i, l := range lane {
		if order[i] == l.ID {
			continue
		}
		if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET fix_lane_seq = ?, updated_at = ?, revision = revision + 1
			WHERE id = ?`, l.FixLaneSeq, toDB(t.now), string(order[i])); err != nil {
			return fmt.Errorf("store: move task %q in the fix lane: %w", order[i], err)
		}
		changed = true
	}
	if !changed {
		return nil
	}
	// The revision triggers do not watch fix_lane_seq, and the rank write may leave the rank as it was.
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO queue_revisions (project, revision) VALUES (?, 1)
		ON CONFLICT (project) DO UPDATE SET revision = revision + 1`, project); err != nil {
		return fmt.Errorf("store: bump the queue revision of project %q: %w", project, err)
	}
	return nil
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
