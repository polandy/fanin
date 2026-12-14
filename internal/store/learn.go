package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

const learnSelect = `SELECT id, project, cause, rule, why, bad, good, trigger, check_cmd, task_id, pr, merged_at, hits,
	last_hit_at, evaluations, evaluated_at FROM learn_entries WHERE ? = '' OR project = ? ORDER BY project, id`

// LearnEntries reads the lessons memory of project, every project's for "", by project and id (SCENARIOS RC-7).
func (s *Store) LearnEntries(ctx context.Context, project string) ([]model.LearnEntry, error) {
	rows, err := s.db.QueryContext(ctx, learnSelect, project, project)
	return scanLearn(rows, err, project)
}

// LearnEntries reads the lessons memory of project inside the transaction.
func (t *Tx) LearnEntries(ctx context.Context, project string) ([]model.LearnEntry, error) {
	rows, err := t.tx.QueryContext(ctx, learnSelect, project, project)
	return scanLearn(rows, err, project)
}

func scanLearn(rows *sql.Rows, err error, project string) (_ []model.LearnEntry, rerr error) {
	if err != nil {
		return nil, fmt.Errorf("store: read the lessons memory of %q: %w", project, err)
	}
	defer func() {
		if err := rows.Close(); err != nil && rerr == nil {
			rerr = fmt.Errorf("store: close the lessons memory of %q: %w", project, err)
		}
	}()
	var out []model.LearnEntry
	for rows.Next() {
		var (
			e                  model.LearnEntry
			cause, task        string
			merged, last, eval int64
		)
		if err := rows.Scan(&e.ID, &e.Project, &cause, &e.Rule, &e.Why, &e.Bad, &e.Good, &e.Trigger, &e.Check, &task,
			&e.PR, &merged, &e.Hits, &last, &e.Evaluations, &eval); err != nil {
			return nil, fmt.Errorf("store: scan a lessons memory entry of %q: %w", project, err)
		}
		e.Cause, e.TaskID = model.RedCause(cause), model.TaskID(task)
		e.MergedAt, e.LastHit, e.EvaluatedAt = fromDB(merged), fromDB(last), fromDB(eval)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the lessons memory of %q: %w", project, err)
	}
	return out, nil
}

// AddLearnEntry inserts e with one hit, last hit now, and returns its id (SCENARIOS RC-7).
func (t *Tx) AddLearnEntry(ctx context.Context, e model.LearnEntry) (int64, error) {
	res, err := t.tx.ExecContext(ctx, `INSERT INTO learn_entries (project, cause, rule, why, bad, good, trigger,
		check_cmd, task_id, pr, merged_at, hits, last_hit_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		e.Project, string(e.Cause), e.Rule, e.Why, e.Bad, e.Good, e.Trigger, e.Check, string(e.TaskID), e.PR,
		toDB(e.MergedAt), toDB(t.now))
	if err != nil {
		return 0, fmt.Errorf("store: add lesson %q of %s: %w", e.Rule, e.Project, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: id of lesson %q of %s: %w", e.Rule, e.Project, err)
	}
	return id, nil
}

// StrengthenLearnEntry counts one more hit on entry id of project now and fills its empty fields from e
// (SCENARIOS RC-9).
func (t *Tx) StrengthenLearnEntry(ctx context.Context, project string, id int64, e model.LearnEntry) error {
	return t.learnUpdate(ctx, project, id, `UPDATE learn_entries SET hits = hits + 1, last_hit_at = ?,
		why = CASE WHEN why = '' THEN ? ELSE why END, bad = CASE WHEN bad = '' THEN ? ELSE bad END,
		good = CASE WHEN good = '' THEN ? ELSE good END, trigger = CASE WHEN trigger = '' THEN ? ELSE trigger END,
		check_cmd = CASE WHEN check_cmd = '' THEN ? ELSE check_cmd END WHERE project = ? AND id = ?`,
		toDB(t.now), e.Why, e.Bad, e.Good, e.Trigger, e.Check, project, id)
}

// DeleteLearnEntry removes entry id of project; an unknown one is ErrNotFound (SCENARIOS RC-10, RC-13).
func (t *Tx) DeleteLearnEntry(ctx context.Context, project string, id int64) error {
	return t.learnUpdate(ctx, project, id, `DELETE FROM learn_entries WHERE project = ? AND id = ?`, project, id)
}

// DeleteLearnEntry removes entry id of project in its own transaction (SCENARIOS RC-13).
func (s *Store) DeleteLearnEntry(ctx context.Context, project string, id int64) error {
	return s.Transition(ctx, func(ctx context.Context, tx *Tx) error { return tx.DeleteLearnEntry(ctx, project, id) })
}

func (t *Tx) learnUpdate(ctx context.Context, project string, id int64, query string, args ...any) error {
	res, err := t.tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("store: lessons memory entry %d of %s: %w", id, project, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: lessons memory entry %d of %s: %w", id, project, err)
	}
	if n == 0 {
		return fmt.Errorf("%w: lessons memory entry %d of project %s; list them with fanin lessons", ErrNotFound, id,
			project)
	}
	return nil
}

// CountLearn adds n to the outcome counter of project's lessons memory (SCENARIOS RC-8, RC-14).
func (t *Tx) CountLearn(ctx context.Context, project string, outcome model.LearnOutcome, n int) error {
	if n == 0 {
		return nil
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO learn_counts (project, outcome, n) VALUES (?, ?, ?)
		ON CONFLICT (project, outcome) DO UPDATE SET n = n + excluded.n`, project, string(outcome), n); err != nil {
		return fmt.Errorf("store: count %s lessons of %s: %w", outcome, project, err)
	}
	return nil
}

// LearnCounts reads the outcome counters per project, of every project for "" (SCENARIOS RC-14).
func (s *Store) LearnCounts(ctx context.Context, project string) (_ map[string]model.LearnCounts, rerr error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, outcome, n FROM learn_counts WHERE ? = '' OR project = ?`,
		project, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the lesson counts of %q: %w", project, err)
	}
	defer func() {
		if err := rows.Close(); err != nil && rerr == nil {
			rerr = fmt.Errorf("store: close the lesson counts of %q: %w", project, err)
		}
	}()
	out := map[string]model.LearnCounts{}
	for rows.Next() {
		var (
			p, outcome string
			n          int
		)
		if err := rows.Scan(&p, &outcome, &n); err != nil {
			return nil, fmt.Errorf("store: scan a lesson count of %q: %w", project, err)
		}
		if out[p] == nil {
			out[p] = model.LearnCounts{}
		}
		out[p][model.LearnOutcome(outcome)] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the lesson counts of %q: %w", project, err)
	}
	return out, nil
}

// SetLearnEntryEvaluation records the evaluation of entry id: how many evaluations found it inconclusive and, for
// an effective one, when it was judged (SCENARIOS LR-13).
func (t *Tx) SetLearnEntryEvaluation(ctx context.Context, project string, id int64, evaluations int,
	effective bool) error {
	at := int64(0)
	if effective {
		at = toDB(t.now)
	}
	return t.learnUpdate(ctx, project, id, `UPDATE learn_entries SET evaluations = ?, evaluated_at = ?
		WHERE project = ? AND id = ?`, evaluations, at, project, id)
}
