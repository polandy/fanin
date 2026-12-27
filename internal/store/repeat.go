package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// RepeatKind is the call a drain repeat runs again.
type RepeatKind string

// The calls a drain repeats (SCENARIOS RP-60).
const (
	RepeatVerify RepeatKind = "verify"
	RepeatPush   RepeatKind = "push"
)

// Repeat is a verify or push of a run that a drain refused or cut; fanind runs it again once after the restart,
// bound to Head (SCENARIOS RP-60 to RP-62).
type Repeat struct {
	RunID model.RunID
	Kind  RepeatKind
	Head  string
	// Branch, Title and Body are the push's input.
	Branch, Title, Body string
	Since               time.Time
	// Started is set once fanind began to run it again.
	Started bool
}

// PutRepeat stores r, replacing the run's repeat of the same kind and clearing its start.
func (t *Tx) PutRepeat(ctx context.Context, r Repeat) error {
	if r.Kind != RepeatVerify && r.Kind != RepeatPush || r.Head == "" {
		return fmt.Errorf("%w: repeat %q of run %q at head %q; give kind verify or push and a head", ErrInvalid,
			r.Kind, r.RunID, r.Head)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO drain_repeats (run_id, kind, head, branch, title, body, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (run_id, kind) DO UPDATE SET head = excluded.head,
		branch = excluded.branch, title = excluded.title, body = excluded.body, created_at = excluded.created_at,
		started_at = 0`, string(r.RunID), string(r.Kind), r.Head, r.Branch, r.Title, r.Body, toDB(t.now)); err != nil {
		return fmt.Errorf("store: store the %s repeat of run %q: %w", r.Kind, r.RunID, err)
	}
	return nil
}

// StartRepeat marks the run's repeat of kind started and returns the row it started, which may be newer than one
// listed before; a started or missing one is false.
func (t *Tx) StartRepeat(ctx context.Context, run model.RunID, kind RepeatKind) (Repeat, bool, error) {
	r := Repeat{RunID: run, Kind: kind, Started: true}
	var since int64
	err := t.tx.QueryRowContext(ctx, `UPDATE drain_repeats SET started_at = ? WHERE run_id = ? AND kind = ?
		AND started_at = 0 RETURNING head, branch, title, body, created_at`, toDB(t.now), string(run), string(kind)).
		Scan(&r.Head, &r.Branch, &r.Title, &r.Body, &since)
	if errors.Is(err, sql.ErrNoRows) {
		return Repeat{}, false, nil
	}
	if err != nil {
		return Repeat{}, false, fmt.Errorf("store: start the %s repeat of run %q: %w", kind, run, err)
	}
	r.Since = fromDB(since)
	return r, true, nil
}

// DropRepeat removes the run's repeat of kind; a missing one is no error.
func (t *Tx) DropRepeat(ctx context.Context, run model.RunID, kind RepeatKind) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM drain_repeats WHERE run_id = ? AND kind = ?`, string(run),
		string(kind)); err != nil {
		return fmt.Errorf("store: drop the %s repeat of run %q: %w", kind, run, err)
	}
	return nil
}

// DropStartedRepeat removes the run's repeat of kind only while it is started, so a newer call stored meanwhile
// stays.
func (t *Tx) DropStartedRepeat(ctx context.Context, run model.RunID, kind RepeatKind) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM drain_repeats WHERE run_id = ? AND kind = ? AND started_at != 0`,
		string(run), string(kind)); err != nil {
		return fmt.Errorf("store: drop the started %s repeat of run %q: %w", kind, run, err)
	}
	return nil
}

// UnstartRepeat clears the start of the run's repeat of kind, keeping it for the next replay; a newer call stored
// meanwhile is left as it is.
func (t *Tx) UnstartRepeat(ctx context.Context, run model.RunID, kind RepeatKind) error {
	if _, err := t.tx.ExecContext(ctx, `UPDATE drain_repeats SET started_at = 0 WHERE run_id = ? AND kind = ?
		AND started_at != 0`, string(run), string(kind)); err != nil {
		return fmt.Errorf("store: unstart the %s repeat of run %q: %w", kind, run, err)
	}
	return nil
}

// endRunRows closes the tool questions and drops the repeats of run, which ended in state.
func (t *Tx) endRunRows(ctx context.Context, run model.RunID, state model.RunState) error {
	if err := t.closeRunToolQuestions(ctx, run, state); err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM drain_repeats WHERE run_id = ?`, string(run)); err != nil {
		return fmt.Errorf("store: drop the repeats of run %q: %w", run, err)
	}
	return nil
}

// Repeats lists the stored repeats by run and kind.
func (s *Store) Repeats(ctx context.Context) ([]Repeat, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, kind, head, branch, title, body, created_at, started_at
		FROM drain_repeats ORDER BY run_id, kind`)
	if err != nil {
		return nil, fmt.Errorf("store: read the repeats: %w", err)
	}
	defer rows.Close()
	var out []Repeat
	for rows.Next() {
		var (
			r              Repeat
			run, kind      string
			since, started int64
		)
		if err := rows.Scan(&run, &kind, &r.Head, &r.Branch, &r.Title, &r.Body, &since, &started); err != nil {
			return nil, fmt.Errorf("store: read the repeats: %w", err)
		}
		r.RunID, r.Kind, r.Since, r.Started = model.RunID(run), RepeatKind(kind), fromDB(since), started != 0
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read the repeats: %w", err)
	}
	return out, nil
}

// HasRepeat reports whether run has a stored repeat.
func (s *Store) HasRepeat(ctx context.Context, run model.RunID) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM drain_repeats WHERE run_id = ?`, string(run)).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("store: read the repeats of run %q: %w", run, err)
	}
	return n > 0, nil
}
