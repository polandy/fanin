package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// BudgetCheck is a run whose budget moved since the scheduler last checked it. Rev counts the moves.
type BudgetCheck struct {
	Project string
	TaskID  model.TaskID
	RunID   model.RunID
	Rev     int64
}

func (t *Tx) queueBudgetCheck(ctx context.Context, id model.RunID, project string, task model.TaskID) error {
	_, err := t.tx.ExecContext(ctx, `INSERT INTO budget_checks (run_id, project, task_id, rev) VALUES (?, ?, ?, 1)
		ON CONFLICT (run_id) DO UPDATE SET rev = rev + 1`, string(id), project, string(task))
	if err != nil {
		return fmt.Errorf("store: queue the budget check of run %q: %w", id, err)
	}
	return nil
}

// BudgetChecks returns the runs whose budget moved and was not yet checked, oldest run first.
func (s *Store) BudgetChecks(ctx context.Context) ([]BudgetCheck, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, task_id, run_id, rev FROM budget_checks ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("store: read the budget checks: %w", err)
	}
	return scanAll(rows, func(sc scanner) (BudgetCheck, error) {
		var c BudgetCheck
		var task, run string
		err := sc.Scan(&c.Project, &task, &run, &c.Rev)
		c.TaskID, c.RunID = model.TaskID(task), model.RunID(run)
		return c, err
	})
}

// ClearBudgetCheck drops c once checked; a later report of the run (a higher Rev) keeps the check queued. It sends
// no change signal.
func (s *Store) ClearBudgetCheck(ctx context.Context, c BudgetCheck) error {
	if _, err := s.exec(ctx, "ClearBudgetCheck", `DELETE FROM budget_checks WHERE run_id = ? AND rev = ?`, string(c.RunID),
		c.Rev); err != nil {
		return fmt.Errorf("store: clear the budget check of run %q: %w", c.RunID, err)
	}
	return nil
}
