package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/model"
)

// NeedTokens returns the median billable tokens of the worker phases of the finished runs of project, shape and
// mdl, and false while fewer than minRuns such runs exist (SCENARIOS QD-3).
func (s *Store) NeedTokens(ctx context.Context, project string, shape model.Shape, mdl string,
	minRuns int) (int64, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT SUM(u.input_tokens), SUM(u.cache_creation_tokens),
		SUM(u.cache_read_tokens), SUM(u.output_tokens) FROM token_usage u JOIN runs r ON r.id = u.run_id
		WHERE u.project = ? AND u.shape = ? AND u.model = ? AND u.phase IN `+workerPhaseSQL+` AND r.ended_at > 0
		GROUP BY u.run_id`, project, string(shape), s.costTable().Normalize(mdl))
	if err != nil {
		return 0, false, fmt.Errorf("store: read the run needs of %s %s %s: %w", project, shape, mdl, err)
	}
	needs, err := scanAll(rows, func(sc scanner) (int64, error) {
		var c model.TokenCount
		err := sc.Scan(&c.Input, &c.CacheCreation, &c.CacheRead, &c.Output)
		return c.Billable(), err
	})
	if err != nil {
		return 0, false, fmt.Errorf("store: read the run needs of %s %s %s: %w", project, shape, mdl, err)
	}
	if len(needs) < minRuns || len(needs) == 0 {
		return 0, false, nil
	}
	slices.Sort(needs)
	mid := len(needs) / 2
	if len(needs)%2 == 1 {
		return needs[mid], true, nil
	}
	return (needs[mid-1] + needs[mid]) / 2, true, nil
}
