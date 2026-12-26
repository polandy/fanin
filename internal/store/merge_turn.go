package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// nextMergePosition is the place behind every task of the project's line, parked ones included.
const nextMergePosition = `(SELECT COALESCE(MAX(position), 0) + 1 FROM merge_turns WHERE project = ?)`

// EnterMergeLine puts gating task id at the end of its project's merge line; a task already in line keeps its position
// and is no longer parked (SCENARIOS MG-44). The row goes when the task leaves gating.
func (t *Tx) EnterMergeLine(ctx context.Context, project string, id model.TaskID) error {
	if project == "" || id == "" {
		return fmt.Errorf("%w: merge line entry of project %q task %q; name both", ErrInvalid, project, id)
	}
	res, err := t.tx.ExecContext(ctx, `INSERT INTO merge_turns (task_id, project, position, entered_at)
		SELECT id, ?, `+nextMergePosition+`, ? FROM tasks WHERE id = ? AND state = ?
		ON CONFLICT (task_id) DO UPDATE SET parked = 0`,
		project, project, toDB(t.now), id, string(model.TaskGating))
	if err != nil {
		return fmt.Errorf("store: enter task %s into the merge line of %q: %w", id, project, err)
	}
	return t.inMergeLine(res, id)
}

// TakeMergeTurn gives task id the merge turn from now; a turn it already has keeps its start.
func (t *Tx) TakeMergeTurn(ctx context.Context, id model.TaskID) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE merge_turns SET turn_since = COALESCE(turn_since, ?), parked = 0
		WHERE task_id = ?`, toDB(t.now), id)
	if err != nil {
		return fmt.Errorf("store: give task %s the merge turn: %w", id, err)
	}
	return t.inMergeLine(res, id)
}

// ApproveMergeTurn records what the merge of task id was approved with (SCENARIOS MG-50).
func (t *Tx) ApproveMergeTurn(ctx context.Context, id model.TaskID, a model.MergeApproval) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE merge_turns SET head = ?, config = ?, go = ? WHERE task_id = ?`, a.Head,
		a.Config, a.Go, id)
	if err != nil {
		return fmt.Errorf("store: record the approval of the merge of task %s: %w", id, err)
	}
	return t.inMergeLine(res, id)
}

// ParkMergeTurn takes the merge turn from task id, which keeps its position but is out of the line until it enters
// again (SCENARIOS MG-46); a task that left the line is no error.
func (t *Tx) ParkMergeTurn(ctx context.Context, id model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE merge_turns SET turn_since = NULL, parked = 1 WHERE task_id = ?`,
		id); err != nil {
		return fmt.Errorf("store: park task %s in the merge line: %w", id, err)
	}
	return nil
}

// RequeueMergeTurn parks task id behind every task of its line (SCENARIOS MG-47); a task that left it is no error.
func (t *Tx) RequeueMergeTurn(ctx context.Context, id model.TaskID) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE merge_turns SET turn_since = NULL, parked = 1,
		position = (SELECT MAX(m.position) + 1 FROM merge_turns m WHERE m.project = merge_turns.project)
		WHERE task_id = ?`, id); err != nil {
		return fmt.Errorf("store: requeue task %s in the merge line: %w", id, err)
	}
	return nil
}

// SyncMergeTurn records that fanind merges the base into green head of task id; discarded is true when an earlier
// catch-up of another head is thereby thrown away (SCENARIOS MG-49). A task outside the line records nothing.
func (t *Tx) SyncMergeTurn(ctx context.Context, id model.TaskID, head string) (discarded bool, err error) {
	var before string
	err = t.tx.QueryRowContext(ctx, `SELECT synced_head FROM merge_turns WHERE task_id = ?`, id).Scan(&before)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("store: read the last catch-up of task %s: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE merge_turns SET synced_head = ? WHERE task_id = ?`, head,
		id); err != nil {
		return false, fmt.Errorf("store: record the catch-up of task %s: %w", id, err)
	}
	return before != "" && before != head, nil
}

func (t *Tx) inMergeLine(res sql.Result, id model.TaskID) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: merge line of task %s: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("%w: task %s is not in a merge line; only a gating task enters one", ErrNotFound, id)
	}
	return nil
}

// MergeTurns returns the merge lines of every project, parked tasks included, by project and position.
func (s *Store) MergeTurns(ctx context.Context) ([]model.MergeTurn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id, project, position, entered_at, turn_since, parked, synced_head,
		head, config, go
		FROM merge_turns ORDER BY project, position`)
	if err != nil {
		return nil, fmt.Errorf("store: read the merge lines: %w", err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.MergeTurn, error) {
		var (
			m       model.MergeTurn
			entered int64
			since   sql.NullInt64
		)
		err := sc.Scan(&m.TaskID, &m.Project, &m.Position, &entered, &since, &m.Parked, &m.SyncedHead,
			&m.Approved.Head, &m.Approved.Config, &m.Approved.Go)
		m.EnteredAt = fromDB(entered)
		if since.Valid {
			m.Since = fromDB(since.Int64)
		}
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the merge lines: %w", err)
	}
	return out, nil
}
