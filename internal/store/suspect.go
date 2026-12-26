package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// AddSuspectTest records one report of a test red outside a worker's diff, at the transaction's time, and appends
// suspect_test with the test as detail (see SCENARIOS BR-2).
func (t *Tx) AddSuspectTest(ctx context.Context, s model.SuspectTest) error {
	switch {
	case s.Project == "":
		return fmt.Errorf("%w: suspect test %q has no project; set SuspectTest.Project", ErrInvalid, s.Test)
	case s.Test == "":
		return fmt.Errorf("%w: suspect test of task %q has no test; set SuspectTest.Test", ErrInvalid, s.TaskID)
	case s.TaskID == "":
		return fmt.Errorf("%w: suspect test %q has no task; set SuspectTest.TaskID", ErrInvalid, s.Test)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO suspect_tests (project, test, task_id, run_id, fix_task,
		reported_at) VALUES (?, ?, ?, ?, ?, ?)`, s.Project, s.Test, string(s.TaskID), string(s.RunID),
		string(s.FixTask), toDB(t.now)); err != nil {
		return fmt.Errorf("store: add suspect test %q of project %q: %w", s.Test, s.Project, err)
	}
	_, err := t.AppendEvent(ctx, model.Event{
		Type: model.EventSuspectTest, Project: s.Project, TaskID: s.TaskID, RunID: s.RunID, Detail: s.Test,
	})
	return err
}

// SuspectTests reads every report of test in project, oldest first.
func (t *Tx) SuspectTests(ctx context.Context, project, test string) ([]model.SuspectTest, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT project, test, task_id, run_id, fix_task, reported_at
		FROM suspect_tests WHERE project = ? AND test = ? ORDER BY reported_at, rowid`, project, test)
	if err != nil {
		return nil, fmt.Errorf("store: read suspect test %q of project %q: %w", test, project, err)
	}
	return scanAll(rows, scanSuspect)
}

func scanSuspect(row scanner) (model.SuspectTest, error) {
	var s model.SuspectTest
	var task, run, fix string
	var at int64
	if err := row.Scan(&s.Project, &s.Test, &task, &run, &fix, &at); err != nil {
		return model.SuspectTest{}, err
	}
	s.TaskID, s.RunID, s.FixTask, s.At = model.TaskID(task), model.RunID(run), model.TaskID(fix), fromDB(at)
	return s, nil
}

// AddSuspectWait records that task waits on the fix of test and appends suspect_wait with the test as detail
// (SCENARIOS BR-6); a task that already waits on it keeps its row.
func (t *Tx) AddSuspectWait(ctx context.Context, project, test string, task model.TaskID) error {
	switch {
	case project == "" || test == "":
		return fmt.Errorf("%w: suspect wait of task %q needs a project and a test; set both", ErrInvalid, task)
	case task == "":
		return fmt.Errorf("%w: suspect wait on %q has no task; set the task", ErrInvalid, test)
	}
	res, err := t.tx.ExecContext(ctx, `INSERT OR IGNORE INTO suspect_waits (project, test, task_id, waited_at)
		VALUES (?, ?, ?, ?)`, project, test, string(task), toDB(t.now))
	if err != nil {
		return fmt.Errorf("store: add suspect wait of task %q on %q: %w", task, test, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventSuspectWait, Project: project, TaskID: task, Detail: test})
	return err
}

// SuspectWaiters reads the tasks that wait on the fix of test in project, oldest first.
func (t *Tx) SuspectWaiters(ctx context.Context, project, test string) ([]model.TaskID, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT task_id FROM suspect_waits WHERE project = ? AND test = ?
		ORDER BY waited_at, rowid`, project, test)
	if err != nil {
		return nil, fmt.Errorf("store: read the waiters of suspect test %q of project %q: %w", test, project, err)
	}
	return scanAll(rows, func(row scanner) (model.TaskID, error) {
		var id string
		err := row.Scan(&id)
		return model.TaskID(id), err
	})
}

// DropSuspectWait forgets task's wait on test; a missing row is no error.
func (t *Tx) DropSuspectWait(ctx context.Context, test string, task model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM suspect_waits WHERE task_id = ? AND test = ?`, string(task),
		test); err != nil {
		return fmt.Errorf("store: drop suspect wait of task %q on %q: %w", task, test, err)
	}
	return nil
}

// FixedSuspects reads the tests whose fix task is task, oldest first, without repeats.
func (t *Tx) FixedSuspects(ctx context.Context, project string, task model.TaskID) ([]string, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT DISTINCT test FROM suspect_tests WHERE project = ? AND fix_task = ?
		ORDER BY test`, project, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the suspect tests fixed by task %q: %w", task, err)
	}
	return scanAll(rows, func(row scanner) (string, error) {
		var s string
		err := row.Scan(&s)
		return s, err
	})
}

// TaskSuspectWaits reads the tests whose fix task task waits on, oldest first.
func (s *Store) TaskSuspectWaits(ctx context.Context, task model.TaskID) ([]string, error) {
	return taskSuspectWaits(ctx, s.db, task)
}

func taskSuspectWaits(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, task model.TaskID) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT test FROM suspect_waits WHERE task_id = ? ORDER BY waited_at, rowid`,
		string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the suspect waits of task %q: %w", task, err)
	}
	return scanAll(rows, func(row scanner) (string, error) {
		var s string
		err := row.Scan(&s)
		return s, err
	})
}

// SuspectWaitsOf is TaskSuspectWaits for all the tasks in one read; a task without a wait is absent.
func (s *Store) SuspectWaitsOf(ctx context.Context, ids []model.TaskID) (map[model.TaskID][]string, error) {
	out := map[model.TaskID][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, test FROM suspect_waits WHERE task_id IN (`+marks+`)
		ORDER BY waited_at, rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the suspect waits of %d tasks: %w", len(ids), err)
	}
	waits, err := scanAll(rows, func(row scanner) ([2]string, error) {
		var w [2]string
		err := row.Scan(&w[0], &w[1])
		return w, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the suspect waits of %d tasks: %w", len(ids), err)
	}
	for _, w := range waits {
		out[model.TaskID(w[0])] = append(out[model.TaskID(w[0])], w[1])
	}
	return out, nil
}

// FixWaiters reads the tasks that wait on a test that task is the fix task of, oldest first.
func (s *Store) FixWaiters(ctx context.Context, task model.TaskID) ([]model.TaskID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.task_id FROM suspect_waits w WHERE w.test IN
		(SELECT test FROM suspect_tests WHERE fix_task = ?) ORDER BY w.waited_at, w.rowid`, string(task))
	if err != nil {
		return nil, fmt.Errorf("store: read the tasks waiting on the fix %q: %w", task, err)
	}
	return scanAll(rows, func(row scanner) (model.TaskID, error) {
		var id string
		err := row.Scan(&id)
		return model.TaskID(id), err
	})
}

// SuspectWaitsOf is TaskSuspectWaits inside the transaction.
func (t *Tx) SuspectWaitsOf(ctx context.Context, task model.TaskID) ([]string, error) {
	return taskSuspectWaits(ctx, t.tx, task)
}
