package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// RedCauses returns the red gate verdicts of project (every project when empty) in the window (from, to], oldest
// first, each with its stored cause or the one derived from an older verdict (SCENARIOS RC-1, RC-2).
func (s *Store) RedCauses(ctx context.Context, project string, from, to time.Time) ([]model.RedCauseRow, error) {
	return s.redCausesBetween(ctx, project, toDB(from), toDB(to))
}

// redCausesBetween reads the red verdicts of project ("" for all) at lo < at <= hi.
func (s *Store) redCausesBetween(ctx context.Context, project string, lo, hi int64) ([]model.RedCauseRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, type, project, task_id, run_id, at, detail, from_state, to_state,
		actor, attrs FROM events WHERE type = ? AND at > ? AND at <= ? AND (? = '' OR project = ?) ORDER BY seq`,
		string(model.EventGateVerdict), lo, hi, project, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the red verdicts of %q: %w", project, err)
	}
	evs, err := scanAll(rows, scanEvent)
	if err != nil {
		return nil, fmt.Errorf("store: read the red verdicts of %q: %w", project, err)
	}
	var out []model.RedCauseRow
	for _, ev := range evs {
		if c, ok := model.RedCauseOf(ev); ok {
			out = append(out, model.RedCauseRow{TaskID: ev.TaskID, Project: ev.Project, Cause: c, At: ev.At})
		}
	}
	return out, nil
}
