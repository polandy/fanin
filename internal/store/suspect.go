package store

import (
	"context"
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
