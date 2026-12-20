package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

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
	return s.counts(ctx, "events per type", `SELECT `+projectName+`, `+typeName+`, COUNT(*) FROM events e
		GROUP BY e.project_id, e.type_id ORDER BY 1, 2`)
}

// FindingCount is the review findings of one project with one rule and layer.
type FindingCount struct {
	Project string
	Rule    string
	Layer   string
	N       int
}

// FindingCounts returns the review_finding events per project, rule and layer, read from each event's JSON detail
// (SCENARIOS QL-15); a detail that is no finding is an error.
func (s *Store) FindingCounts(ctx context.Context) ([]FindingCount, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+projectName+`, e.detail FROM events e WHERE e.type_id = `+typeID+` ORDER BY e.seq`,
		string(model.EventReviewFinding))
	if err != nil {
		return nil, fmt.Errorf("store: count review findings: %w", err)
	}
	type row struct{ project, detail string }
	found, err := scanAll(rows, func(sc scanner) (row, error) {
		var r row
		return r, sc.Scan(&r.project, &r.detail)
	})
	if err != nil {
		return nil, fmt.Errorf("store: count review findings: %w", err)
	}
	var out []FindingCount
	index := map[FindingCount]int{}
	for _, r := range found {
		var f model.Finding
		if err := json.Unmarshal([]byte(r.detail), &f); err != nil {
			return nil, fmt.Errorf("store: a %s event of project %q has detail %q, want a finding as JSON: %w",
				model.EventReviewFinding, r.project, r.detail, err)
		}
		key := FindingCount{Project: r.project, Rule: f.Rule, Layer: string(f.Layer)}
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, key)
		}
		out[i].N++
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.Project+"\x00"+a.Rule+"\x00"+a.Layer < b.Project+"\x00"+b.Rule+"\x00"+b.Layer
	})
	return out, nil
}

// NudgeCounts returns the worker_nudged events of each run of task, counted by nudge template (SCENARIOS OB-5).
func (s *Store) NudgeCounts(ctx context.Context, task model.TaskID) (map[model.RunID]map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+runIDExpr+`, e.detail, COUNT(*) FROM events e
		WHERE e.task_id = ? AND +e.type_id = `+typeID+` GROUP BY 1, 2`, string(task), string(model.EventWorkerNudged))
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

// NudgeCountsOf is NudgeCounts for every task in ids in one read; run ids are unique, so the runs share one map.
func (s *Store) NudgeCountsOf(ctx context.Context, ids []model.TaskID) (map[model.RunID]map[string]int, error) {
	out := map[model.RunID]map[string]int{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := taskMarks(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT `+runIDExpr+`, e.detail, COUNT(*) FROM events e
		WHERE e.type_id = `+typeID+` AND e.task_id IN (`+marks+`) GROUP BY 1, 2`, append([]any{string(model.EventWorkerNudged)}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("store: count the nudges of %d tasks: %w", len(ids), err)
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
		return nil, fmt.Errorf("store: count the nudges of %d tasks: %w", len(ids), err)
	}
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
