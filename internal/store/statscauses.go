package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// StatsCauses counts the recurring costs of project (every project when empty) in the window (from, to] from the
// live events; tasks labelled learn or learn-fix count nowhere (SCENARIOS SF-89).
func (s *Store) StatsCauses(ctx context.Context, project string, from, to time.Time) (model.CauseStats, error) {
	out, err := s.statsCauses(ctx, project, toDB(from), toDB(to))
	if err != nil {
		return model.CauseStats{}, fmt.Errorf("store: read the recurring costs of %q: %w", project, err)
	}
	return out, nil
}

func (s *Store) statsCauses(ctx context.Context, project string, lo, hi int64) (model.CauseStats, error) {
	var out model.CauseStats
	skip, err := s.learnTaskIDs(ctx)
	if err != nil {
		return out, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.type_id IN (`+typeID+`, `+typeID+`, `+typeID+`)
		AND e.at > ? AND e.at <= ? AND (? = '' OR e.project_id = `+projectID+`) ORDER BY e.seq`,
		string(model.EventGateVerdict), string(model.EventOwnerIntervened), string(model.EventQuestionAnswered),
		lo, hi, project, project)
	if err != nil {
		return out, err
	}
	evs, err := s.evq().all(ctx, rows)
	if err != nil {
		return out, err
	}
	gated := map[model.TaskID]bool{}
	tasks := map[string]map[model.TaskID]bool{}
	events := map[string]int{}
	for _, ev := range evs {
		if ev.TaskID == "" || skip[ev.TaskID] {
			continue
		}
		if ev.Type == model.EventGateVerdict {
			gated[ev.TaskID] = true
		}
		if key, ok := model.CauseKeyOf(ev); ok {
			if tasks[key] == nil {
				tasks[key] = map[model.TaskID]bool{}
			}
			tasks[key][ev.TaskID] = true
			events[key]++
		}
	}
	out.Gated = len(gated)
	for key, ids := range tasks {
		out.Counts = append(out.Counts, model.CauseCount{Key: key, Tasks: len(ids), Events: events[key]})
	}
	slices.SortFunc(out.Counts, func(a, b model.CauseCount) int { return strings.Compare(a.Key, b.Key) })
	var oldest, answers int64
	if err := s.db.QueryRowContext(ctx, `SELECT
		COALESCE((SELECT MIN(at) FROM events), 0),
		COALESCE((SELECT MIN(e.at) FROM events e WHERE e.type_id = `+typeID+`
			AND CASE WHEN json_valid(e.attrs) THEN json_extract(e.attrs, '$.answer') IS NOT NULL END), 0)`,
		string(model.EventQuestionAnswered)).Scan(&oldest, &answers); err != nil {
		return model.CauseStats{}, err
	}
	if oldest != 0 {
		out.Oldest = fromDB(oldest)
	}
	if answers != 0 {
		out.AnswersFrom = fromDB(answers)
	}
	return out, nil
}

// learnTaskIDs are the tasks whose events count in no recurring cost.
func (s *Store) learnTaskIDs(ctx context.Context) (map[model.TaskID]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tasks WHERE labels LIKE ? OR labels LIKE ?`,
		`%"`+model.LabelLearn+`"%`, `%"`+model.LabelLearnFix+`"%`)
	if err != nil {
		return nil, err
	}
	ids, err := scanAll(rows, func(sc scanner) (model.TaskID, error) {
		var id string
		err := sc.Scan(&id)
		return model.TaskID(id), err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[model.TaskID]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}
