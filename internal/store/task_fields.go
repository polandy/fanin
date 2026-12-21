package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// SetTaskAfter replaces the tasks that task id waits on; the caller logs why (see SCENARIOS OA-12).
func (t *Tx) SetTaskAfter(ctx context.Context, id model.TaskID, after []model.TaskID) error {
	return t.SetTaskAfterLevels(ctx, id, after, nil)
}

// SetTaskAfterLevels is SetTaskAfter with the verified edges named: nil keeps those of the current waits that stay, a
// list replaces them (SCENARIOS CH-64).
func (t *Tx) SetTaskAfterLevels(ctx context.Context, id model.TaskID, after, verified []model.TaskID) error {
	cur, err := readTask(ctx, t.tx, id)
	if err != nil {
		return err
	}
	if verified == nil {
		verified = cur.AfterVerified
	}
	enc, err := encodeAfter(after, verified)
	if err != nil {
		return fmt.Errorf("store: encode after of task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET after_ids = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, enc, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set after of task %q: %w", id, err)
	}
	return nil
}

// SetTaskSupersededBy points task id at the task that replaces it; the owner package checks the rules and logs
// task_superseded (see SCENARIOS OA-48).
func (t *Tx) SetTaskSupersededBy(ctx context.Context, id, by model.TaskID) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET superseded_by = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, string(by), toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set superseded_by of task %q: %w", id, err)
	}
	return nil
}

// SetTaskPriority sets the dispatch priority of task id; an unknown priority is ErrUnknownValue.
func (t *Tx) SetTaskPriority(ctx context.Context, id model.TaskID, p model.Priority) error {
	if _, err := model.ParsePriority(string(p)); err != nil {
		return fmt.Errorf("%w: task %q: %w", ErrInvalid, id, err)
	}
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET priority = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, string(p), toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set priority of task %q: %w", id, err)
	}
	return nil
}

// SetTaskLane sets the lane of task id; the caller checks the name against the project's lanes (SCENARIOS CH-66).
func (t *Tx) SetTaskLane(ctx context.Context, id model.TaskID, lane string) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET lane = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, lane, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set lane of task %q: %w", id, err)
	}
	return nil
}

// TaskLane reads the lane of task id inside the transaction (SCENARIOS CH-66).
func (t *Tx) TaskLane(ctx context.Context, id model.TaskID) (string, error) {
	var lane string
	if err := t.tx.QueryRowContext(ctx, `SELECT lane FROM tasks WHERE id = ?`, string(id)).Scan(&lane); err != nil {
		return "", notFound(err, "task", string(id))
	}
	return lane, nil
}

// SetTaskAllowedPaths replaces the file scope of task id; the caller validates paths with scope.Validate.
func (t *Tx) SetTaskAllowedPaths(ctx context.Context, id model.TaskID, paths []string) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	body, err := json.Marshal(nonNil(paths))
	if err != nil {
		return fmt.Errorf("store: encode allowed paths of task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET allowed_paths = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`, string(body), toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set allowed paths of task %q: %w", id, err)
	}
	return nil
}

// SetTaskFixLane puts task id in the fix lane for good; ownerTask also marks it an owner task, so it spawns its own
// prompt (see SCENARIOS OA-32).
func (t *Tx) SetTaskFixLane(ctx context.Context, id model.TaskID, ownerTask bool) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET fix_lane = 1, owner_task = MAX(owner_task, ?), updated_at = ?,
		revision = revision + 1 WHERE id = ?`, boolToDB(ownerTask), toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: put task %q in the fix lane: %w", id, err)
	}
	return t.stampFixLane(ctx, id)
}

// SetTaskStartNow marks fix-lane task id to start at the next dispatch pass, ahead of every queued task (SCENARIOS
// CH-63); leaving queued clears it.
func (t *Tx) SetTaskStartNow(ctx context.Context, id model.TaskID) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET start_now = 1, updated_at = ?, revision = revision + 1
		WHERE id = ?`, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: start task %q now: %w", id, err)
	}
	return nil
}

// StartNowTasks returns the tasks of project ("" for every project) the owner starts now; a task that left queued
// lost the mark (SCENARIOS CH-63). The column stays out of taskColumns, so stores at an older schema still read tasks.
func (s *Store) StartNowTasks(ctx context.Context, project string) (map[model.TaskID]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tasks WHERE start_now = 1 AND (? = '' OR project = ?)`,
		project, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the start now tasks of %q: %w", project, err)
	}
	ids, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id string
		err := sc.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the start now tasks of %q: %w", project, err)
	}
	out := make(map[model.TaskID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// stampFixLane gives task id the next place in the fix lane's queue unless it already has one (SCENARIOS CH-21).
func (t *Tx) stampFixLane(ctx context.Context, id model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET fix_lane_seq = (SELECT COALESCE(MAX(fix_lane_seq), 0) + 1
		FROM tasks) WHERE id = ? AND fix_lane_seq = 0`, string(id)); err != nil {
		return fmt.Errorf("store: queue task %q in the fix lane: %w", id, err)
	}
	return nil
}

// SetTaskModelChoice stores the model the model rules chose for task id and the rule that chose it (see SCENARIOS
// MC-5).
func (t *Tx) SetTaskModelChoice(ctx context.Context, id model.TaskID, mdl, rule string) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET chosen_model = ?, model_rule = ?, updated_at = ?,
		revision = revision + 1 WHERE id = ?`, mdl, rule, toDB(t.now), string(id)); err != nil {
		return fmt.Errorf("store: set model choice of task %q: %w", id, err)
	}
	return nil
}

// RaiseTaskModelLevel moves task id up its model_ladder to level and stores the ladder model as its choice; a level
// at or below the stored one writes nothing and returns false, so the level never goes down (SCENARIOS MC-9).
func (t *Tx) RaiseTaskModelLevel(ctx context.Context, id model.TaskID, level int, mdl string) (bool, error) {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return false, err
	}
	res, err := t.tx.ExecContext(ctx, `UPDATE tasks SET model_level = ?, chosen_model = ?, model_rule = ?, updated_at = ?,
		revision = revision + 1 WHERE id = ? AND model_level < ?`, level, mdl, model.LadderRule(level), toDB(t.now),
		string(id), level)
	if err != nil {
		return false, fmt.Errorf("store: raise the model level of task %q to %d: %w", id, level, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: raise the model level of task %q to %d: %w", id, level, err)
	}
	if n > 0 {
		t.touch(id)
	}
	return n > 0, nil
}

// setIntakeWarnings records the thin-task findings of a task just created; no findings write nothing.
func (t *Tx) setIntakeWarnings(ctx context.Context, id model.TaskID, ws []model.IntakeWarning) error {
	if len(ws) == 0 {
		return nil
	}
	body, err := json.Marshal(ws)
	if err != nil {
		return fmt.Errorf("store: encode intake warnings of task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET intake_warnings = ? WHERE id = ?`, string(body), string(id)); err != nil {
		return fmt.Errorf("store: set intake warnings of task %q: %w", id, err)
	}
	return nil
}
