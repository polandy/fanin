package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// SetFixCause records the red cause task id fixes, replacing an earlier one (SCENARIOS CH-39).
func (t *Tx) SetFixCause(ctx context.Context, id model.TaskID, c model.FixCause) error {
	tests, err := json.Marshal(nonNil(c.Tests))
	if err != nil {
		return fmt.Errorf("store: encode the cause tests of task %q: %w", id, err)
	}
	files, err := json.Marshal(nonNil(c.Files))
	if err != nil {
		return fmt.Errorf("store: encode the cause files of task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO fix_causes (task_id, cause_key, tests, files) VALUES (?, ?, ?, ?)
		ON CONFLICT (task_id) DO UPDATE SET cause_key = excluded.cause_key, tests = excluded.tests,
		files = excluded.files`, string(id), c.Key, string(tests), string(files)); err != nil {
		return fmt.Errorf("store: record the cause of task %q: %w", id, err)
	}
	return nil
}

// FixCause reads the cause recorded for task id; ok is false when none was.
func (t *Tx) FixCause(ctx context.Context, id model.TaskID) (c model.FixCause, ok bool, err error) {
	var tests, files string
	err = t.tx.QueryRowContext(ctx, `SELECT cause_key, tests, files FROM fix_causes WHERE task_id = ?`, string(id)).
		Scan(&c.Key, &tests, &files)
	if errors.Is(err, sql.ErrNoRows) {
		return model.FixCause{}, false, nil
	}
	if err != nil {
		return model.FixCause{}, false, fmt.Errorf("store: read the cause of task %q: %w", id, err)
	}
	if err := json.Unmarshal([]byte(tests), &c.Tests); err != nil {
		return model.FixCause{}, false, corrupt("fix cause", string(id), err)
	}
	if err := json.Unmarshal([]byte(files), &c.Files); err != nil {
		return model.FixCause{}, false, corrupt("fix cause", string(id), err)
	}
	return c, true, nil
}

// LaneMatch returns the open fix-lane task of project other than except that fixes the same cause as c: the same
// key, a shared test name or a shared file. A lane task without a recorded cause is read from its own text.
func (t *Tx) LaneMatch(ctx context.Context, project string, except model.TaskID,
	c model.FixCause) (model.FixMatch, bool, error) {
	tasks, err := t.ProjectTasks(ctx, project)
	if err != nil {
		return model.FixMatch{}, false, err
	}
	for _, o := range tasks {
		if o.ID == except || !o.FixLane || o.DuplicateOf != "" || o.State.Terminal() || o.State == model.TaskPostMerge {
			continue
		}
		have, ok, err := t.FixCause(ctx, o.ID)
		if err != nil {
			return model.FixMatch{}, false, err
		}
		if !ok {
			have = model.CauseOfText("", o.Title+"\n"+o.Prompt)
		}
		if why, hit := c.Overlap(have); hit {
			return model.FixMatch{Task: o.ID, Why: why}, true, nil
		}
	}
	return model.FixMatch{}, false, nil
}

// EnterFixLane puts task id in the fix lane with cause c, unless an open lane task fixes the same cause and force is
// unset: then id stays queued behind that task, a fix_duplicate event names both, and the match is returned.
func (t *Tx) EnterFixLane(ctx context.Context, id model.TaskID, ownerTask bool, c model.FixCause,
	force bool) (model.FixMatch, bool, error) {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return model.FixMatch{}, false, err
	}
	if !force {
		m, dup, err := t.LaneMatch(ctx, task.Project, id, c)
		if err != nil || dup {
			if dup {
				err = t.markDuplicate(ctx, task, m, c)
			}
			return m, dup, err
		}
	}
	if err := t.SetTaskFixLane(ctx, id, ownerTask); err != nil {
		return model.FixMatch{}, false, err
	}
	if err := t.SetFixCause(ctx, id, c); err != nil {
		return model.FixMatch{}, false, err
	}
	return model.FixMatch{}, false, t.setDuplicateOf(ctx, id, "")
}

func (t *Tx) markDuplicate(ctx context.Context, task model.Task, m model.FixMatch, c model.FixCause) error {
	if err := t.SetFixCause(ctx, task.ID, c); err != nil {
		return err
	}
	if task.DuplicateOf == m.Task {
		return nil
	}
	if err := t.setDuplicateOf(ctx, task.ID, m.Task); err != nil {
		return err
	}
	_, err := t.AppendEvent(ctx, model.Event{Type: model.EventFixDuplicate, Project: task.Project, TaskID: task.ID,
		Detail: m.DuplicateWaiting() + " (task " + string(task.ID) + ")"})
	return err
}

// ClearDuplicate lets task id leave the queue behind the task it duplicates.
func (t *Tx) ClearDuplicate(ctx context.Context, id model.TaskID) error {
	return t.setDuplicateOf(ctx, id, "")
}

func (t *Tx) setDuplicateOf(ctx context.Context, id, of model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET duplicate_of = ?, updated_at = ?, revision = revision + 1
		WHERE id = ? AND duplicate_of <> ?`, string(of), toDB(t.now), string(id), string(of)); err != nil {
		return fmt.Errorf("store: set the duplicate of task %q: %w", id, err)
	}
	return nil
}

// Duplicates returns the tasks queued behind lane task id, oldest first.
func (t *Tx) Duplicates(ctx context.Context, id model.TaskID) ([]model.Task, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT `+taskColumns+` FROM tasks WHERE duplicate_of = ?
		ORDER BY created_at, id`, string(id))
	if err != nil {
		return nil, fmt.Errorf("store: read the duplicates of task %q: %w", id, err)
	}
	return scanAll(rows, scanTask)
}

// RepointDuplicates moves the duplicates of lane task from to lane task to (SCENARIOS CH-39).
func (t *Tx) RepointDuplicates(ctx context.Context, from, to model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET duplicate_of = ?, updated_at = ?, revision = revision + 1
		WHERE duplicate_of = ?`, string(to), toDB(t.now), string(from)); err != nil {
		return fmt.Errorf("store: move the duplicates of task %q to %q: %w", from, to, err)
	}
	return nil
}
