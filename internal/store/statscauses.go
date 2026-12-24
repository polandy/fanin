package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// StatsCauses counts the recurring costs of project (every project when empty) in the window (from, to] from
// cause_hits, which the stats update fills and archive and prune keep (SCENARIOS SF-89).
func (s *Store) StatsCauses(ctx context.Context, project string, from, to time.Time) (model.CauseStats, error) {
	out, err := s.statsCauses(ctx, project, toDB(from), toDB(to))
	if err != nil {
		return model.CauseStats{}, fmt.Errorf("store: read the recurring costs of %q: %w", project, err)
	}
	return out, nil
}

// causeWindow selects the hits of a project ("" for all) at ?1 < at <= ?2.
const causeWindow = ` FROM cause_hits WHERE at > ?1 AND at <= ?2 AND (?3 = '' OR project = ?3)`

func (s *Store) statsCauses(ctx context.Context, project string, lo, hi int64) (model.CauseStats, error) {
	var out model.CauseStats
	rows, err := s.db.QueryContext(ctx, `SELECT key, COUNT(DISTINCT task_id), COUNT(*)`+causeWindow+`
		AND key != '' GROUP BY key ORDER BY key`, lo, hi, project)
	if err != nil {
		return out, err
	}
	out.Counts, err = scanAll(rows, func(sc scanner) (model.CauseCount, error) {
		var c model.CauseCount
		err := sc.Scan(&c.Key, &c.Tasks, &c.Events)
		return c, err
	})
	if err != nil {
		return out, err
	}
	var oldest, answers int64
	if err := s.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(DISTINCT task_id)`+causeWindow+` AND gated != 0),
		COALESCE(NULLIF((SELECT at FROM cause_since WHERE id = 1), 0), (SELECT MIN(at) FROM events), 0),
		COALESCE((SELECT MIN(at) FROM cause_hits WHERE key LIKE 'answer:%'), 0)`, lo, hi, project).
		Scan(&out.Gated, &oldest, &answers); err != nil {
		return out, err
	}
	if oldest != 0 {
		out.Oldest = fromDB(oldest)
	}
	if answers != 0 {
		out.AnswersFrom = fromDB(answers)
	}
	return out, nil
}

// writeCauseHits replaces the recurring cost hits of one task.
func writeCauseHits(ctx context.Context, tx *sql.Tx, id model.TaskID, hits []model.CauseHit) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM cause_hits WHERE task_id = ?`, string(id)); err != nil {
		return fmt.Errorf("store: clear the cause hits of task %q: %w", id, err)
	}
	for _, h := range hits {
		if _, err := tx.ExecContext(ctx, `INSERT INTO cause_hits (task_id, seq, project, key, gated, at)
			VALUES (?, ?, ?, ?, ?, ?)`, string(id), h.Seq, h.Project, h.Key, boolToDB(h.Gated), toDB(h.At)); err != nil {
			return fmt.Errorf("store: write the cause hit of task %q at event %d: %w", id, h.Seq, err)
		}
	}
	return nil
}

// taskLabels reads the labels of a task; a task without a row has none.
func taskLabels(ctx context.Context, q querier, id model.TaskID) ([]string, error) {
	var raw string
	var labels []string
	err := q.QueryRowContext(ctx, `SELECT labels FROM tasks WHERE id = ?`, string(id)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || err == nil && raw == "" {
		return nil, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &labels)
	}
	if err != nil {
		return nil, fmt.Errorf("store: read the labels of task %q: %w", id, err)
	}
	return labels, nil
}
