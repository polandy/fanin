package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
)

// OwnerActEvents returns up to limit events of types that an owner actor appended, with a sequence below before
// (0 reads from the newest), newest first. An owner actor is any actor but none, the queue token and fanind.
func (s *Store) OwnerActEvents(ctx context.Context, types []model.EventType, before int64, limit int) ([]model.Event,
	error) {
	if len(types) == 0 {
		return nil, fmt.Errorf("%w: owner acts without an event type; name the types to read", ErrInvalid)
	}
	args := make([]any, 0, len(types)+5)
	for _, t := range types {
		args = append(args, string(t))
	}
	args = append(args, model.ActorQueue, model.ActorFanind, before, before, limit)
	marks := strings.TrimSuffix(strings.Repeat("?,", len(types)), ",")
	rows, err := s.db.QueryContext(ctx, `SELECT `+eventColumns+` FROM events e
		WHERE e.type_id IN (SELECT id FROM event_types WHERE name IN (`+marks+`))
		AND e.actor NOT IN ('', ?, ?) AND (? = 0 OR e.seq < ?) ORDER BY e.seq DESC LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read the owner acts before %d: %w", before, err)
	}
	return s.evq().all(ctx, rows)
}

// ConfirmationByID reads one confirmation as stored; an unknown id is ErrNotFound.
func (s *Store) ConfirmationByID(ctx context.Context, id string) (model.Confirmation, error) {
	n, err := confirmationRow(id)
	if err != nil {
		return model.Confirmation{}, err
	}
	c, err := scanConfirmation(s.db.QueryRowContext(ctx, `SELECT `+confirmationCols+` FROM confirmations WHERE id = ?`, n))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Confirmation{}, fmt.Errorf("%w: confirmation %q; list them with GET /api/v1/confirmations",
			ErrNotFound, id)
	}
	if err != nil {
		return model.Confirmation{}, fmt.Errorf("store: read confirmation %s: %w", id, err)
	}
	return c, nil
}
