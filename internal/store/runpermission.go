package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// runEventsSQL selects the events of one type of one run; arguments: run id, type name.
const runEventsSQL = `SELECT ` + eventColumns + ` FROM events e
	JOIN runs r ON r.task_id = e.task_id AND r.number = e.run_no
	WHERE r.id = ? AND e.type_id = ` + typeID + ` ORDER BY e.seq`

// RunPermissionMode returns the permission mode run id started in, from its run_started event; an event without the
// attribute is a run from before modes were recorded, which ran auto (SCENARIOS PM-18). A run without the event is
// ErrNotFound; an unknown mode fails the event's attrs schema, so it reads as ErrCorrupt.
func (s *Store) RunPermissionMode(ctx context.Context, id model.RunID) (model.PermissionMode, error) {
	evs, err := s.runEvents(ctx, id, model.EventRunStarted)
	if err != nil {
		return "", err
	}
	if len(evs) == 0 {
		return "", fmt.Errorf("%w: run %q has no %s event, so its permission mode is unknown", ErrNotFound, id,
			model.EventRunStarted)
	}
	if raw, ok := evs[0].Attrs[model.AttrPermissionMode]; ok {
		return model.PermissionMode(raw), nil
	}
	return model.PermissionAuto, nil
}

// RunPermissionDenials counts the permission_denied events of run id (SCENARIOS PM-15).
func (s *Store) RunPermissionDenials(ctx context.Context, id model.RunID) (int, error) {
	evs, err := s.runEvents(ctx, id, model.EventPermissionDenied)
	return len(evs), err
}

func (s *Store) runEvents(ctx context.Context, id model.RunID, typ model.EventType) ([]model.Event, error) {
	rows, err := s.db.QueryContext(ctx, runEventsSQL, string(id), string(typ))
	if err != nil {
		return nil, fmt.Errorf("store: read the %s events of run %q: %w", typ, id, err)
	}
	return s.evq().all(ctx, rows)
}
