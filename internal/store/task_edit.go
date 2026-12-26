package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// Started reports whether task id ever started: it has a run, a plan revision, or a pick or plan lease
// (SCENARIOS IN-8).
func (t *Tx) Started(ctx context.Context, id model.TaskID) (bool, error) {
	var started bool
	if err := t.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE task_id = ?)
		OR EXISTS (SELECT 1 FROM plans WHERE task_id = ?)
		OR EXISTS (SELECT 1 FROM leases WHERE task_id = ? AND kind IN (?, ?))`, string(id), string(id), string(id),
		string(model.LeasePick), string(model.LeasePlan)).Scan(&started); err != nil {
		return false, fmt.Errorf("store: read whether task %q started: %w", id, err)
	}
	return started, nil
}

// QueuedBy returns the actor that queued task id: the actor of its task_created event (SCENARIOS IN-11).
func (t *Tx) QueuedBy(ctx context.Context, id model.TaskID) (string, error) {
	var actor string
	err := t.tx.QueryRowContext(ctx, `SELECT e.actor FROM events e WHERE e.task_id = ? AND e.type_id = `+typeID+`
		ORDER BY e.seq LIMIT 1`,
		string(id), string(model.EventTaskCreated)).Scan(&actor)
	if err != nil {
		return "", notFound(err, "task_created event of task", string(id))
	}
	return actor, nil
}

// EditTask writes next over the editable fields of task id at revision rev, keeps the values before in
// task_edits and logs task_edited naming the changed fields; it returns them, none when next changes nothing
// (SCENARIOS IN-7). The caller checks that the task never started.
func (t *Tx) EditTask(ctx context.Context, id model.TaskID, rev int64, next model.TaskText) ([]string, error) {
	task, err := readTask(ctx, t.tx, id)
	if err != nil {
		return nil, err
	}
	if task.Revision != rev {
		return nil, &StaleRevisionError{Task: id, Expected: rev, Actual: task.Revision}
	}
	if _, err := model.ParsePriority(string(next.Priority)); err != nil {
		return nil, fmt.Errorf("%w: task %q: %w", ErrInvalid, id, err)
	}
	if next.After, next.AfterStarted, err = t.openStarts(ctx, next.After, next.AfterStarted); err != nil {
		return nil, fmt.Errorf("store: edit the waits of task %q: %w", id, err)
	}
	before := task.Text()
	fields := before.Changed(next)
	if len(fields) == 0 {
		return nil, nil
	}
	after, err := encodeAfter(next.After, next.AfterVerified, next.AfterStarted)
	if err != nil {
		return nil, fmt.Errorf("store: encode after of task %q: %w", id, err)
	}
	prevAfter, err := encodeAfter(before.After, before.AfterVerified, before.AfterStarted)
	if err != nil {
		return nil, fmt.Errorf("store: encode after of task %q: %w", id, err)
	}
	if next.Prompt != task.Prompt {
		// runs that read the old prompt keep it as their own hint
		if _, err := t.tx.ExecContext(ctx, `UPDATE runs SET hint = ?, hint_is_prompt = 0 WHERE task_id = ? AND hint_is_prompt = 1`,
			model.CapHint(task.Prompt), string(id)); err != nil {
			return nil, fmt.Errorf("store: keep the prompt of task %q as the hint of its runs: %w", id, err)
		}
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET title = ?, prompt = ?, owner_model = ?, priority = ?,
		after_ids = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`, next.Title, next.Prompt, next.Model,
		string(next.Priority), after, toDB(t.now), string(id)); err != nil {
		return nil, fmt.Errorf("store: edit task %q: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO task_edits (task_id, at, actor, fields, title, prompt, model,
		priority, after_ids) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, string(id), toDB(t.now), model.CapField(t.actor),
		strings.Join(fields, ","), before.Title, before.Prompt, before.Model, string(before.Priority),
		prevAfter); err != nil {
		return nil, fmt.Errorf("store: keep the text of task %q before its edit: %w", id, err)
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventTaskEdited, Project: task.Project, TaskID: id,
		Detail: model.EditDetail + strings.Join(fields, ", ")})
	return fields, err
}

// TaskEdits reads the edits of task id, oldest first (SCENARIOS IN-7).
func (s *Store) TaskEdits(ctx context.Context, id model.TaskID) ([]model.TaskEdit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, at, actor, fields, title, prompt, model, priority, after_ids
		FROM task_edits WHERE task_id = ? ORDER BY seq`, string(id))
	if err != nil {
		return nil, fmt.Errorf("store: read the edits of task %q: %w", id, err)
	}
	edits, err := scanAll(rows, func(sc scanner) (model.TaskEdit, error) {
		var (
			e                       model.TaskEdit
			at                      int64
			fields, priority, after string
		)
		if err := sc.Scan(&e.Seq, &at, &e.Actor, &fields, &e.Before.Title, &e.Before.Prompt, &e.Before.Model,
			&priority, &after); err != nil {
			return e, err
		}
		e.TaskID, e.At, e.Fields, e.Before.Priority = id, fromDB(at), strings.Split(fields, ","), model.Priority(priority)
		if e.Before.After, e.Before.AfterVerified, e.Before.AfterStarted, err = decodeAfterLevels(after); err != nil {
			return e, corrupt("after of an edit of task", string(id), err)
		}
		return e, nil
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the edits of task %q: %w", id, err)
	}
	return edits, nil
}
