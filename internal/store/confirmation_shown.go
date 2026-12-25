package store

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// shownConfirmations takes now, now, now and the oldest expiry still shown. A row is expired whether it is still
// stored pending or was closed expired; only the newest row of an action and task is shown once expired.
const shownConfirmations = `SELECT ` + confirmationCols + ` FROM confirmations AS c
	WHERE (status = 'pending' AND expires_at > ?)
	OR (status IN ('pending', 'expired') AND expires_at <= ? AND expires_at > ? AND dismissed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM confirmations AS n WHERE n.action = c.action AND n.task_id = c.task_id AND n.id > c.id))
	ORDER BY expires_at <= ?, CASE WHEN expires_at > ? THEN expires_at ELSE -expires_at END, id`

// ShownConfirmations lists what the owner should still see at now (SCENARIOS UT-2): the pending rows, the next to
// expire first, then the expired ones of the last ConfirmationShown, the latest first.
func (s *Store) ShownConfirmations(ctx context.Context, now time.Time) ([]model.Confirmation, error) {
	at := toDB(now)
	out, err := s.queryConfirmations(ctx, shownConfirmations, at, at, toDB(now.Add(-model.ConfirmationShown)), at, at)
	if err != nil {
		return nil, fmt.Errorf("store: list the shown confirmations: %w", err)
	}
	for i := range out {
		out[i].Status = model.ConfirmPending
		if !out[i].ExpiresAt.After(now) {
			out[i].Status = model.ConfirmExpired
		}
	}
	return out, nil
}

// DueConfirmationReminders lists the pending confirmations that expire within ConfirmReminderLead of now and have no
// reminder yet; one requested with no more than that lead gets none.
func (s *Store) DueConfirmationReminders(ctx context.Context, now time.Time) ([]model.Confirmation, error) {
	out, err := s.queryConfirmations(ctx, `SELECT `+confirmationCols+` FROM confirmations WHERE status = 'pending'
		AND expires_at > ? AND expires_at <= ? AND reminded_at IS NULL AND expires_at - requested_at > ?
		ORDER BY expires_at, id`,
		toDB(now), toDB(now.Add(model.ConfirmReminderLead)), model.ConfirmReminderLead.Nanoseconds())
	if err != nil {
		return nil, fmt.Errorf("store: list the due confirmation reminders: %w", err)
	}
	return out, nil
}

// DismissConfirmation hides an expired confirmation from the shown set and leaves its status. One that has not
// expired at now is model.ErrConfirmationNotExpired; dismissing again keeps the first time.
func (t *Tx) DismissConfirmation(ctx context.Context, id string, now time.Time) error {
	c, err := t.Confirmation(ctx, id)
	if err != nil {
		return err
	}
	expired := c.Status == model.ConfirmExpired || (c.Status == model.ConfirmPending && !c.ExpiresAt.After(now))
	if !expired {
		return fmt.Errorf("%w: %s is %s until %s; dismiss it once it expired", model.ErrConfirmationNotExpired,
			id, c.Status, c.ExpiresAt.Format(time.RFC3339))
	}
	n, err := confirmationRow(id)
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE confirmations SET dismissed_at = COALESCE(dismissed_at, ?) WHERE id = ?`,
		toDB(now), n); err != nil {
		return fmt.Errorf("store: dismiss confirmation %s: %w", id, err)
	}
	return nil
}

// MarkConfirmationReminded records when the reminder of a confirmation went out. An unknown id is ErrNotFound.
func (t *Tx) MarkConfirmationReminded(ctx context.Context, id string, at time.Time) error {
	if _, err := t.Confirmation(ctx, id); err != nil {
		return err
	}
	n, err := confirmationRow(id)
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE confirmations SET reminded_at = ? WHERE id = ?`, toDB(at), n); err != nil {
		return fmt.Errorf("store: mark confirmation %s reminded: %w", id, err)
	}
	return nil
}

// queryConfirmations reads every row of a query over confirmationCols; a failed read is an error, never a short list.
func (s *Store) queryConfirmations(ctx context.Context, query string, args ...any) ([]model.Confirmation, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []model.Confirmation
	for rows.Next() {
		c, err := scanConfirmation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
