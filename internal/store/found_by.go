package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// escapesBetween reads the tasks with a finder created at lo < at <= hi and when the column started; an unreadable
// table is an error, never no escapes (SCENARIOS SF-104, SF-106).
func (s *Store) escapesBetween(ctx context.Context, lo, hi int64) ([]model.EscapeRow, time.Time, error) {
	var from int64
	if err := s.db.QueryRowContext(ctx, `SELECT found_by_from FROM stats_state WHERE id = 1`).Scan(&from); err != nil {
		return nil, time.Time{}, fmt.Errorf("store: read where found_by starts: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, project, found_by, created_at FROM tasks
		WHERE found_by != '' AND created_at > ? AND created_at <= ? ORDER BY created_at, id`, lo, hi)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("store: read the escaped defects: %w", err)
	}
	out, err := scanAll(rows, func(sc scanner) (model.EscapeRow, error) {
		var (
			r       model.EscapeRow
			id, by  string
			created int64
		)
		if err := sc.Scan(&id, &r.Project, &by, &created); err != nil {
			return r, err
		}
		r.TaskID, r.At = model.TaskID(id), fromDB(created)
		var err error
		if r.FoundBy, err = model.ParseFoundBy(by); err != nil {
			return r, corrupt("task", id, err)
		}
		return r, nil
	})
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("store: read the escaped defects: %w", err)
	}
	return out, fromDB(from), nil
}
