package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// QueueRevision reads the revision of project's queue; triggers bump it on every change to the project's queued and
// paused tasks or their pick order, and a project whose queue never changed has 0 (SCENARIOS OA-61).
func (s *Store) QueueRevision(ctx context.Context, project string) (int64, error) {
	return queueRevision(ctx, s.db, project)
}

// QueueRevision reads the revision of project's queue inside the transaction (SCENARIOS OA-61).
func (t *Tx) QueueRevision(ctx context.Context, project string) (int64, error) {
	return queueRevision(ctx, t.tx, project)
}

// QueueOrder lists the ids of project's queued and paused tasks in rank order, ties by id (SCENARIOS OA-61).
func (t *Tx) QueueOrder(ctx context.Context, project string) ([]model.TaskID, error) {
	queue, err := t.queueRanks(ctx, project, "")
	if err != nil {
		return nil, err
	}
	ids := make([]model.TaskID, len(queue))
	for i, q := range queue {
		ids[i] = q.ID
	}
	return ids, nil
}

func queueRevision(ctx context.Context, q querier, project string) (int64, error) {
	var rev int64
	err := q.QueryRowContext(ctx, `SELECT revision FROM queue_revisions WHERE project = ?`, project).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: read the queue revision of project %q: %w", project, err)
	}
	return rev, nil
}
