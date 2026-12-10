package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

const markerSQL = `SELECT id, at, kind, label FROM stats_markers`

func scanMarker(sc scanner) (model.Marker, error) {
	var (
		m    model.Marker
		at   int64
		kind string
	)
	if err := sc.Scan(&m.ID, &at, &kind, &m.Label); err != nil {
		return model.Marker{}, err
	}
	m.At, m.Kind = fromDB(at), model.MarkerKind(kind)
	return m, nil
}

// checkMarker refuses a marker the table would not take, with the fix in the message.
func checkMarker(m model.Marker) (model.Marker, error) {
	kind, err := model.ParseMarkerKind(string(m.Kind))
	if err != nil {
		return m, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	m.Kind, m.Label = kind, strings.TrimSpace(m.Label)
	if m.Label == "" || len(m.Label) > model.MaxMarkerLabel {
		return m, fmt.Errorf("%w: marker label %q; give 1 to %d bytes of text", ErrInvalid, m.Label, model.MaxMarkerLabel)
	}
	return m, nil
}

// AddStatsMarker stores a change marker; a zero time is now (SCENARIOS SF-38).
func (s *Store) AddStatsMarker(ctx context.Context, m model.Marker) (model.Marker, error) {
	return s.addMarker(ctx, m, "")
}

func (s *Store) addMarker(ctx context.Context, m model.Marker, ref string) (model.Marker, error) {
	m, err := checkMarker(m)
	if err != nil {
		return model.Marker{}, err
	}
	err = s.Transition(ctx, func(ctx context.Context, tx *Tx) error {
		if m.At.IsZero() {
			m.At = tx.now
		}
		res, err := tx.tx.ExecContext(ctx, `INSERT INTO stats_markers (at, kind, label, ref) VALUES (?, ?, ?, ?)`,
			toDB(m.At), string(m.Kind), m.Label, ref)
		if err != nil {
			return fmt.Errorf("store: add the stats marker %q: %w", m.Label, err)
		}
		m.ID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return model.Marker{}, err
	}
	m.At = m.At.UTC()
	return m, nil
}

// EnsureReleaseMarker adds a release marker for the build ref unless the newest release marker is already for it, and
// reports whether it added one. A return to an earlier build is a change and adds one (SCENARIOS SF-40).
func (s *Store) EnsureReleaseMarker(ctx context.Context, ref, label string) (bool, error) {
	var last string
	err := s.db.QueryRowContext(ctx, `SELECT ref FROM stats_markers WHERE kind = ? ORDER BY at DESC, id DESC LIMIT 1`,
		string(model.MarkerRelease)).Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("store: read the newest release marker: %w", err)
	}
	if err == nil && last == ref {
		return false, nil
	}
	if _, err := s.addMarker(ctx, model.Marker{Kind: model.MarkerRelease, Label: label}, ref); err != nil {
		return false, err
	}
	return true, nil
}

// StatsMarkers lists the markers in (from, to] oldest first; a zero from is no lower bound.
func (s *Store) StatsMarkers(ctx context.Context, from, to time.Time) ([]model.Marker, error) {
	rows, err := s.db.QueryContext(ctx, markerSQL+` WHERE at > ? AND at <= ? ORDER BY at, id`, toDB(from), toDB(to))
	if err != nil {
		return nil, fmt.Errorf("store: read the stats markers: %w", err)
	}
	out, err := scanAll(rows, scanMarker)
	if err != nil {
		return nil, fmt.Errorf("store: read the stats markers: %w", err)
	}
	return out, nil
}

// StatsMarker reads one marker; an unknown ID is ErrNotFound.
func (s *Store) StatsMarker(ctx context.Context, id int64) (model.Marker, error) {
	m, err := scanMarker(s.db.QueryRowContext(ctx, markerSQL+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Marker{}, fmt.Errorf("%w: stats marker %d; list them with GET /api/v1/stats/markers", ErrNotFound, id)
	}
	if err != nil {
		return model.Marker{}, fmt.Errorf("store: read the stats marker %d: %w", id, err)
	}
	return m, nil
}
