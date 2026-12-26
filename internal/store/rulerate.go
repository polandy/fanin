package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// reviewCauses matches the cause of every check row.
const reviewCauses = model.ReviewRuleCausePrefix + "%"

// ratedTasks joins live events to the tasks a check is rated on: created after a time, no learn or check task.
const ratedTasks = ` FROM events e JOIN tasks t ON t.id = e.task_id WHERE e.type_id = ` + typeID + `
	AND e.project_id = ` + projectID + ` AND e.at <= ? AND t.project = ? AND t.created_at > ? AND t.labels NOT LIKE ?
	AND NOT EXISTS (SELECT 1 FROM learn_tasks c WHERE c.task_id = t.id AND c.cause LIKE ?)`

func ratedArgs(event model.EventType, project string, createdAfter, to time.Time) []any {
	return []any{string(event), project, toDB(to), project, toDB(createdAfter), `%"` + model.LabelLearn + `"%`,
		reviewCauses}
}

// RuleTasks counts the distinct tasks created after createdAfter with a finding of rule up to to (SCENARIOS QL-43).
func (s *Store) RuleTasks(ctx context.Context, project, rule string, createdAfter, to time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT e.task_id)`+ratedTasks+`
		AND json_extract(e.detail, '$.rule') = ?`,
		append(ratedArgs(model.EventReviewFinding, project, createdAfter, to), rule)...).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count the tasks of %s with a finding of rule %q: %w", project, rule, err)
	}
	return n, nil
}

// ReviewedTasks counts the distinct tasks created after createdAfter with a review result up to to (SCENARIOS QL-43).
func (s *Store) ReviewedTasks(ctx context.Context, project string, createdAfter, to time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(DISTINCT e.task_id)`+ratedTasks,
		ratedArgs(model.EventReviewResult, project, createdAfter, to)...).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count the reviewed tasks of %s: %w", project, err)
	}
	return n, nil
}

// RuleLeaks returns the newest n findings RuleTasks counts, newest first (SCENARIOS QL-44).
func (s *Store) RuleLeaks(ctx context.Context, project, rule string, createdAfter, to time.Time,
	n int) ([]model.RuleLeak, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.task_id, COALESCE(NULLIF(t.pr, 0), (SELECT json_extract(r.result, '$.PR')
		FROM runs r WHERE r.task_id = t.id AND json_valid(r.result) AND json_extract(r.result, '$.PR') > 0
		ORDER BY r.started_at DESC LIMIT 1), 0), COALESCE(json_extract(e.detail, '$.path'), '')`+ratedTasks+`
		AND json_extract(e.detail, '$.rule') = ? ORDER BY e.seq DESC LIMIT ?`,
		append(ratedArgs(model.EventReviewFinding, project, createdAfter, to), rule, n)...)
	if err != nil {
		return nil, fmt.Errorf("store: read the leaks of rule %q of %s: %w", rule, project, err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.RuleLeak, error) {
		var l model.RuleLeak
		return l, sc.Scan(&l.TaskID, &l.PR, &l.Path)
	})
	if err != nil {
		return nil, fmt.Errorf("store: read the leaks of rule %q of %s: %w", rule, project, err)
	}
	return out, nil
}

// OpenCheckTasks counts the check tasks of project that have not ended: those a lesson keeps as its proposal and
// those of a check row (SCENARIOS QL-9, QL-44).
func (t *Tx) OpenCheckTasks(ctx context.Context, project string) (int, error) {
	rows, err := t.tx.QueryContext(ctx, `SELECT state FROM tasks WHERE project = ?1 AND (id IN
		(SELECT proposal FROM lessons WHERE project = ?1) OR id IN
		(SELECT task_id FROM learn_tasks WHERE project = ?1 AND cause LIKE ?2))`, project, reviewCauses)
	if err != nil {
		return 0, fmt.Errorf("store: read the open check tasks of %s: %w", project, err)
	}
	states, err := scanAll(rows, func(sc scanner) (model.TaskState, error) {
		var s string
		err := sc.Scan(&s)
		return model.TaskState(s), err
	})
	if err != nil {
		return 0, fmt.Errorf("store: read the open check tasks of %s: %w", project, err)
	}
	n := 0
	for _, s := range states {
		if !s.Terminal() {
			n++
		}
	}
	return n, nil
}
