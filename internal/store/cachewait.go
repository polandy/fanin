package store

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// CacheWaitInputs reads the stats input of every task with an event in (from, to]: its whole event log, runs and
// ledger, so the idle waits inside the window can be told from the log (SCENARIOS SF-47).
func (s *Store) CacheWaitInputs(ctx context.Context, from, to time.Time) ([]model.Input, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT task_id FROM events WHERE at > ? AND at <= ? AND task_id != ''
		ORDER BY task_id`, toDB(from), toDB(to))
	if err != nil {
		return nil, fmt.Errorf("store: list the tasks active in the cache wait window: %w", err)
	}
	ids, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id string
		err := sc.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list the tasks active in the cache wait window: %w", err)
	}
	out := make([]model.Input, 0, len(ids))
	for _, id := range ids {
		in, err := statsInput(ctx, s.evq(), id, math.MaxInt64)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}
