package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

const stackColumns = `s.run_id, s.task_id, s.project, s.on_task, s.branch, s.pr, s.synced_head, s.head, s.told_head,
	s.sent_back_head, s.done_head, s.ended`

// SetRunStack stores the stack relation of a run, replacing its earlier state (SCENARIOS CH-78, CH-88).
func (t *Tx) SetRunStack(ctx context.Context, r model.RunStack) error {
	if r.RunID == "" || r.TaskID == "" || r.Project == "" || r.On == "" || r.Branch == "" || r.PR <= 0 ||
		r.Synced == "" || r.Head == "" {
		return fmt.Errorf("%w: stack of run %q of task %q on %q (branch %q, PR %d, synced %q, head %q); set all of them",
			ErrInvalid, r.RunID, r.TaskID, r.On, r.Branch, r.PR, r.Synced, r.Head)
	}
	if r.Ended != "" && !slices.Contains(model.AllStackEnds, r.Ended) {
		return fmt.Errorf("%w: stack of run %q ended %q; use one of %v", ErrInvalid, r.RunID, r.Ended, model.AllStackEnds)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO run_stacks (run_id, task_id, project, on_task, branch, pr,
		synced_head, head, told_head, sent_back_head, done_head, ended, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (run_id) DO UPDATE SET on_task = excluded.on_task, branch = excluded.branch, pr = excluded.pr,
		synced_head = excluded.synced_head, head = excluded.head, told_head = excluded.told_head,
		sent_back_head = excluded.sent_back_head, done_head = excluded.done_head, ended = excluded.ended`,
		string(r.RunID), string(r.TaskID), r.Project, string(r.On), r.Branch, r.PR, r.Synced, r.Head, r.Told,
		r.SentBack, r.Done, string(r.Ended), toDB(t.now)); err != nil {
		return fmt.Errorf("store: set the stack of run %q: %w", r.RunID, err)
	}
	return nil
}

// CarryStack hands the active stack relation of the task's previous run to its new run; the caller creates the run in
// the same transaction (SCENARIOS CH-88).
func (t *Tx) CarryStack(ctx context.Context, run model.Run) error {
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO run_stacks (run_id, task_id, project, on_task, branch, pr,
		synced_head, head, told_head, sent_back_head, done_head, ended, created_at)
		SELECT ?, s.task_id, s.project, s.on_task, s.branch, s.pr, s.synced_head, s.head, s.told_head, s.sent_back_head,
		'', '', ? FROM run_stacks s JOIN runs r ON r.id = s.run_id
		WHERE s.task_id = ? AND s.ended = '' AND r.number = (SELECT MAX(number) FROM runs WHERE task_id = ? AND id <> ?)`,
		string(run.ID), toDB(t.now), string(run.TaskID), string(run.TaskID), string(run.ID)); err != nil {
		return fmt.Errorf("store: carry the stack of task %q to run %q: %w", run.TaskID, run.ID, err)
	}
	return nil
}

// ActiveStacks returns the active stack relations of project's open tasks, each of the task's newest run, by task ID
// (SCENARIOS CH-79, CH-88).
func (s *Store) ActiveStacks(ctx context.Context, project string) ([]model.RunStack, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+stackColumns+` FROM run_stacks s
		JOIN runs r ON r.id = s.run_id JOIN tasks t ON t.id = s.task_id
		WHERE s.project = ? AND s.ended = '' AND t.state NOT IN (?, ?)
		AND r.number = (SELECT MAX(number) FROM runs WHERE task_id = s.task_id) ORDER BY s.task_id`,
		project, string(model.TaskDone), string(model.TaskCanceled))
	if err != nil {
		return nil, fmt.Errorf("store: read the stacks of %s: %w", project, err)
	}
	out, err := scanAll(rows, scanStack)
	if err != nil {
		return nil, fmt.Errorf("store: read the stacks of %s: %w", project, err)
	}
	return out, nil
}

func scanStack(sc scanner) (model.RunStack, error) {
	var r model.RunStack
	var run, task, on, ended string
	err := sc.Scan(&run, &task, &r.Project, &on, &r.Branch, &r.PR, &r.Synced, &r.Head, &r.Told, &r.SentBack, &r.Done,
		&ended)
	r.RunID, r.TaskID, r.On, r.Ended = model.RunID(run), model.TaskID(task), model.TaskID(on), model.StackEnd(ended)
	return r, err
}

// RunStack returns the stack relation of run id, active or ended; false when it has none.
func (s *Store) RunStack(ctx context.Context, id model.RunID) (model.RunStack, bool, error) {
	r, err := scanStack(s.db.QueryRowContext(ctx, `SELECT `+stackColumns+` FROM run_stacks s WHERE s.run_id = ?`, string(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return model.RunStack{}, false, nil
	}
	if err != nil {
		return model.RunStack{}, false, fmt.Errorf("store: read the stack of run %q: %w", id, err)
	}
	return r, true, nil
}

// StacksOf returns the active stack relations of the tasks ids, each of the task's newest run (SCENARIOS CH-89).
func (s *Store) StacksOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID]model.RunStack, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+stackColumns+` FROM run_stacks s JOIN runs r ON r.id = s.run_id
		WHERE s.ended = '' AND r.number = (SELECT MAX(number) FROM runs WHERE task_id = s.task_id)`)
	if err != nil {
		return nil, fmt.Errorf("store: read the stacks of %d tasks: %w", len(ids), err)
	}
	all, err := scanAll(rows, scanStack)
	if err != nil {
		return nil, fmt.Errorf("store: read the stacks of %d tasks: %w", len(ids), err)
	}
	out := map[model.TaskID]model.RunStack{}
	for _, r := range all {
		if slices.Contains(ids, r.TaskID) {
			out[r.TaskID] = r
		}
	}
	return out, nil
}
