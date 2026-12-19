package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// AfterWindowLookback is how far before since the after-window read looks for the events of a task that was created
// or started earlier than the merge it waited for.
const AfterWindowLookback = 30 * 24 * time.Hour

// afterWindowTypes are the event types the overlap windows read.
var afterWindowTypes = []model.EventType{model.EventTaskCreated, model.EventTaskState, model.EventMerged,
	model.EventGateVerdict, model.EventReviewResult, model.EventRunStarted}

// AfterWindowData reads the after-edges and the events AfterWindows computes the overlap windows from, for one project
// or for all when project is empty (SCENARIOS SF-42). A row it cannot read fails the read.
func (s *Store) AfterWindowData(ctx context.Context, project string, since time.Time) (model.AfterWindowInput, error) {
	in := model.AfterWindowInput{Since: since}
	rows, err := s.db.QueryContext(ctx, `SELECT id, project, after_ids FROM tasks
		WHERE after_ids != '[]' AND (? = '' OR project = ?) ORDER BY project, id`, project, project)
	if err != nil {
		return model.AfterWindowInput{}, fmt.Errorf("store: read the after-edges: %w", err)
	}
	lists, err := scanAll(rows, scanAfterEdges)
	if err != nil {
		return model.AfterWindowInput{}, fmt.Errorf("store: read the after-edges: %w", err)
	}
	for _, l := range lists {
		in.Edges = append(in.Edges, l...)
	}
	args := []any{toDB(since.Add(-AfterWindowLookback)), project, project}
	marks := make([]string, len(afterWindowTypes))
	for i, typ := range afterWindowTypes {
		marks[i] = "?"
		args = append(args, string(typ))
	}
	rows, err = s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e WHERE e.at > ? AND (? = '' OR e.project_id = `+projectID+`)
		AND e.type_id IN (SELECT id FROM event_types WHERE name IN (`+strings.Join(marks, ", ")+`)) ORDER BY e.seq`, args...)
	if err != nil {
		return model.AfterWindowInput{}, fmt.Errorf("store: read the events of the after-edges: %w", err)
	}
	if in.Events, err = s.evq().all(ctx, rows); err != nil {
		return model.AfterWindowInput{}, fmt.Errorf("store: read the events of the after-edges: %w", err)
	}
	return in, nil
}

// scanAfterEdges reads one task row into its after-edges.
func scanAfterEdges(sc scanner) ([]model.AfterEdge, error) {
	var id, project, after string
	if err := sc.Scan(&id, &project, &after); err != nil {
		return nil, err
	}
	var parents []model.TaskID
	if err := json.Unmarshal([]byte(after), &parents); err != nil {
		return nil, corrupt("task after list", id, err)
	}
	edges := make([]model.AfterEdge, 0, len(parents))
	for _, p := range parents {
		edges = append(edges, model.AfterEdge{Project: project, Child: model.TaskID(id), Parent: p})
	}
	return edges, nil
}
