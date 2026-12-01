package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// NoteFirstReview records the task's first review verdict; a later one leaves it (SCENARIOS OB-10).
func (t *Tx) NoteFirstReview(ctx context.Context, id model.TaskID, v model.ReviewVerdict) error {
	if !v.Valid() {
		return fmt.Errorf("%w: review verdict %q of task %q; send %q or %q", ErrInvalid, v, id, model.ReviewReady,
			model.ReviewNotReady)
	}
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO task_quality (task_id, first_review) VALUES (?, ?)
		ON CONFLICT (task_id) DO UPDATE SET first_review = excluded.first_review WHERE first_review = ''`,
		string(id), string(v))
	if err != nil {
		return fmt.Errorf("store: note the first review of task %q: %w", id, err)
	}
	return nil
}

// CountRedCI adds one red CI run to the task's quality record (SCENARIOS OB-10).
func (t *Tx) CountRedCI(ctx context.Context, id model.TaskID) error {
	if _, err := readTask(ctx, t.tx, id); err != nil {
		return err
	}
	_, err := t.tx.ExecContext(ctx, `INSERT INTO task_quality (task_id, red_ci) VALUES (?, 1)
		ON CONFLICT (task_id) DO UPDATE SET red_ci = red_ci + 1`, string(id))
	if err != nil {
		return fmt.Errorf("store: count a red CI run of task %q: %w", id, err)
	}
	return nil
}

// TaskTokens returns the limit tasks with the newest ledger entries, newest first, each with its tokens per model,
// its PR and its quality record (SCENARIOS OB-9, OB-10).
func (s *Store) TaskTokens(ctx context.Context, limit int) ([]model.TaskTokens, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.project, t.title, t.shape, t.pr,
		COALESCE(q.first_review, ''), COALESCE(q.red_ci, 0),
		(SELECT COALESCE(SUM(r.fix_rounds + r.review_nudges), 0) FROM runs r WHERE r.task_id = t.id),
		COALESCE((SELECT json_extract(r.result, '$.PR') FROM runs r WHERE r.task_id = t.id AND json_valid(r.result)
			AND json_extract(r.result, '$.PR') > 0 ORDER BY r.number DESC LIMIT 1), 0)
		FROM tasks t JOIN (SELECT task_id, MAX(at) AS at, MAX(id) AS last FROM token_usage GROUP BY task_id) u
			ON u.task_id = t.id
		LEFT JOIN task_quality q ON q.task_id = t.id
		ORDER BY u.at DESC, u.last DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: read the per-task token ledger: %w", err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.TaskTokens, error) {
		var tt model.TaskTokens
		var id, shape, review string
		var runPR int
		err := sc.Scan(&id, &tt.Project, &tt.Title, &shape, &tt.PR, &review, &tt.Quality.RedCI,
			&tt.Quality.FixRounds, &runPR)
		tt.TaskID, tt.Shape, tt.Quality.FirstReview = model.TaskID(id), model.Shape(shape), model.ReviewVerdict(review)
		if runPR > 0 {
			tt.PR = runPR
		}
		return tt, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the per-task token ledger: %w", err)
	}
	for i := range out {
		if out[i].ByModel, err = s.taskModels(ctx, out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) taskModels(ctx context.Context, tt model.TaskTokens) ([]model.TokenTotal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT model, `+totalsSQL+` FROM token_usage WHERE task_id = ?
		GROUP BY model ORDER BY model`, string(tt.TaskID))
	if err != nil {
		return nil, fmt.Errorf("store: sum the tokens of task %q: %w", tt.TaskID, err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.TokenTotal, error) {
		g := model.TokenTotal{Project: tt.Project, Shape: tt.Shape}
		err := sc.Scan(append([]any{&g.Model}, totalsDest(&g)...)...)
		return g, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: sum the tokens of task %q: %w", tt.TaskID, err)
	}
	return out, nil
}
