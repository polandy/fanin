package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// Count is one group of a count query: Key is the state or event type, N the rows in it.
type Count struct {
	Project string
	Key     string
	N       int
}

// TaskCounts returns the tasks per project and state.
func (s *Store) TaskCounts(ctx context.Context) ([]Count, error) {
	return s.counts(ctx, "tasks per state", `SELECT project, state, COUNT(*) FROM tasks
		GROUP BY project, state ORDER BY project, state`)
}

// RunCounts returns the runs per project of their task and state.
func (s *Store) RunCounts(ctx context.Context) ([]Count, error) {
	return s.counts(ctx, "runs per state", `SELECT t.project, r.state, COUNT(*) FROM runs r
		JOIN tasks t ON t.id = r.task_id GROUP BY t.project, r.state ORDER BY t.project, r.state`)
}

// EventCounts returns the events per project and type.
func (s *Store) EventCounts(ctx context.Context) ([]Count, error) {
	return s.counts(ctx, "events per type", `SELECT project, type, COUNT(*) FROM events
		GROUP BY project, type ORDER BY project, type`)
}

// NudgeCounts returns the worker_nudged events of each run of task, counted by nudge template (SCENARIOS OB-5).
func (s *Store) NudgeCounts(ctx context.Context, task model.TaskID) (map[model.RunID]map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, detail, COUNT(*) FROM events WHERE task_id = ? AND type = ?
		GROUP BY run_id, detail`, string(task), string(model.EventWorkerNudged))
	if err != nil {
		return nil, fmt.Errorf("store: count the nudges of task %q: %w", task, err)
	}
	type group struct {
		run  model.RunID
		name string
		n    int
	}
	groups, err := scanAll(rows, func(sc scanner) (group, error) {
		var g group
		return g, sc.Scan(&g.run, &g.name, &g.n)
	})
	if err != nil {
		return nil, fmt.Errorf("store: count the nudges of task %q: %w", task, err)
	}
	out := map[model.RunID]map[string]int{}
	for _, g := range groups {
		if out[g.run] == nil {
			out[g.run] = map[string]int{}
		}
		out[g.run][g.name] = g.n
	}
	return out, nil
}

func (s *Store) counts(ctx context.Context, what, query string) ([]Count, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("store: count %s: %w", what, err)
	}
	return scanAll(rows, func(sc scanner) (Count, error) {
		var c Count
		return c, sc.Scan(&c.Project, &c.Key, &c.N)
	})
}
