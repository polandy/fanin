package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// RuleKey is a rule key of a project's review findings: the layer of its newest finding and the distinct tasks.
type RuleKey struct {
	Key   string
	Layer model.Layer
	Tasks int
}

// RuleKeys returns the limit keys of project's review_finding events since since with the most distinct tasks, ties
// by key (SCENARIOS LR-21); a detail that is no finding is an error.
func (s *Store) RuleKeys(ctx context.Context, project string, since time.Time, limit int) ([]RuleKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.task_id, e.detail FROM events e WHERE e.type_id = `+typeID+`
		AND e.project_id = `+projectID+` AND e.at >= ? ORDER BY e.seq`,
		string(model.EventReviewFinding), project, toDB(since))
	if err != nil {
		return nil, fmt.Errorf("store: rule keys of project %q: %w", project, err)
	}
	type row struct{ task, detail string }
	found, err := scanAll(rows, func(sc scanner) (row, error) {
		var r row
		return r, sc.Scan(&r.task, &r.detail)
	})
	if err != nil {
		return nil, fmt.Errorf("store: rule keys of project %q: %w", project, err)
	}
	layers := map[string]model.Layer{}
	tasks := map[string]map[string]bool{}
	for _, r := range found {
		var f model.Finding
		if err := json.Unmarshal([]byte(r.detail), &f); err != nil {
			return nil, fmt.Errorf("store: a %s event of task %q has detail %q, want a finding as JSON: %w",
				model.EventReviewFinding, r.task, r.detail, err)
		}
		layers[f.Rule] = f.Layer
		if tasks[f.Rule] == nil {
			tasks[f.Rule] = map[string]bool{}
		}
		tasks[f.Rule][r.task] = true
	}
	var out []RuleKey
	for key, layer := range layers {
		out = append(out, RuleKey{Key: key, Layer: layer, Tasks: len(tasks[key])})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tasks != out[j].Tasks {
			return out[i].Tasks > out[j].Tasks
		}
		return out[i].Key < out[j].Key
	})
	return out[:min(limit, len(out))], nil
}
