package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// CanceledFor returns the canceled tasks that task by stands for, oldest first: those whose superseded_by chain leads
// to by over failed or canceled tasks (SCENARIOS SP-42).
func (s *Store) CanceledFor(ctx context.Context, by model.TaskID) ([]model.Task, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE replaced(id) AS (SELECT ?1
		UNION SELECT t.id FROM tasks t JOIN replaced r ON t.superseded_by = r.id WHERE t.state IN (?2, ?3))
		SELECT `+currentColumns+` FROM tasks WHERE state = ?3 AND id != ?1 AND id IN (SELECT id FROM replaced)
		ORDER BY created_at, id`, string(by), string(model.TaskFailed), string(model.TaskCanceled))
	if err != nil {
		return nil, fmt.Errorf("store: read the canceled tasks that %q replaces: %w", by, err)
	}
	return scanAll(rows, scanCurrentTask)
}
