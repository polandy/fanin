package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// ErrNotPending is a close of a confirmation that is not pending any more.
var ErrNotPending = errors.New("store: confirmation is not pending")

// confirmationCols is the column list confirmations are read with; scanConfirmation reads it.
const confirmationCols = `id, action, task_id, requested_at, expires_at, status, reason, replacement, cascade, closed_reason,
	requested_by, approves_now, reminded_at, dismissed_at, pr, head`

type rowScanner interface{ Scan(dest ...any) error }

func scanConfirmation(r rowScanner) (model.Confirmation, error) {
	var (
		c                   model.Confirmation
		id, req, exp, casc  int64
		action, task, state string
		reminded, dismissed sql.NullInt64
	)
	if err := r.Scan(&id, &action, &task, &req, &exp, &state, &c.Reason, &c.Replacement, &casc, &c.ClosedReason,
		&c.RequestedBy, &c.ApprovesNow, &reminded, &dismissed, &c.PR, &c.Head); err != nil {
		return model.Confirmation{}, err
	}
	c.ID = model.ConfirmationPrefix + strconv.FormatInt(id, 10)
	c.Action, c.Task, c.Status = model.ConfirmAction(action), model.TaskID(task), model.ConfirmStatus(state)
	c.RequestedAt, c.ExpiresAt, c.Cascade = fromDB(req), fromDB(exp), casc != 0
	c.RemindedAt, c.DismissedAt = fromDB(reminded.Int64), fromDB(dismissed.Int64)
	return c, nil
}

// confirmationRow parses a confirmation id into its row number; anything else is ErrNotFound.
func confirmationRow(id string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(id, model.ConfirmationPrefix), 10, 64)
	if err != nil || !strings.HasPrefix(id, model.ConfirmationPrefix) || n < 1 {
		return 0, fmt.Errorf("%w: confirmation %q; list them with GET /api/v1/confirmations", ErrNotFound, id)
	}
	return n, nil
}

// AddConfirmation stores c as pending until its expiry, now plus ConfirmationTTL, and appends
// confirmation_requested on its task. The same request while one is pending returns that one unchanged, with
// Created false (SCENARIOS OA-68, UT-1); a go for another PR head is another request (OA-106). An empty origin is
// stored as api.
func (t *Tx) AddConfirmation(ctx context.Context, c model.Confirmation) (model.Confirmation, error) {
	if c.Action != model.ConfirmGo && c.Action != model.ConfirmCancel {
		return model.Confirmation{}, fmt.Errorf("%w: confirmation action %q; use go or cancel", ErrInvalid, c.Action)
	}
	row := t.tx.QueryRowContext(ctx, `SELECT `+confirmationCols+` FROM confirmations WHERE status = 'pending'
		AND expires_at > ? AND action = ? AND task_id = ? AND reason = ? AND replacement = ? AND cascade = ?
		AND pr = ? AND head = ?`,
		toDB(t.now), string(c.Action), string(c.Task), c.Reason, string(c.Replacement), c.Cascade, c.PR, c.Head)
	switch same, err := scanConfirmation(row); {
	case err == nil:
		return same, nil
	case !errors.Is(err, sql.ErrNoRows):
		return model.Confirmation{}, fmt.Errorf("store: read the pending confirmation of %s: %w", c.Task, err)
	}
	task, err := t.Task(ctx, c.Task)
	if err != nil {
		return model.Confirmation{}, err
	}
	if c.RequestedBy == "" {
		c.RequestedBy = model.ConfirmOriginAPI
	}
	expires := t.now.Add(model.ConfirmationTTL)
	res, err := t.tx.ExecContext(ctx, `INSERT INTO confirmations (action, task_id, requested_at, expires_at, status, reason,
		replacement, cascade, requested_by, approves_now, pr, head) VALUES (?, ?, ?, ?, 'pending', ?, ?, ?, ?, ?, ?, ?)`,
		string(c.Action), string(c.Task), toDB(t.now), toDB(expires), c.Reason, string(c.Replacement), c.Cascade,
		string(c.RequestedBy), c.ApprovesNow, c.PR, c.Head)
	if err != nil {
		return model.Confirmation{}, fmt.Errorf("store: add a confirmation for %s: %w", c.Task, err)
	}
	n, err := res.LastInsertId()
	if err != nil {
		return model.Confirmation{}, fmt.Errorf("store: add a confirmation for %s: %w", c.Task, err)
	}
	c.ID, c.RequestedAt, c.ExpiresAt, c.Status = model.ConfirmationPrefix+strconv.FormatInt(n, 10), t.now, expires, model.ConfirmPending
	c.Created, c.RemindedAt, c.DismissedAt = true, time.Time{}, time.Time{}
	if _, err := t.AppendEvent(ctx, model.Event{Type: model.EventConfirmationRequested, Project: task.Project,
		TaskID: c.Task, Detail: fmt.Sprintf("%s %s: %s, until %s", c.ID, c.Action, c.Task, expires.UTC().Format("15:04:05")),
		Attrs: model.Attrs{model.AttrOrigin: string(c.RequestedBy),
			model.AttrApprovesNow: strconv.FormatBool(c.ApprovesNow)}}); err != nil {
		return model.Confirmation{}, err
	}
	return c, nil
}

// Confirmation reads one confirmation; a pending one past its expiry still reads pending, the caller compares
// ExpiresAt with Now. An unknown id is ErrNotFound.
func (t *Tx) Confirmation(ctx context.Context, id string) (model.Confirmation, error) {
	n, err := confirmationRow(id)
	if err != nil {
		return model.Confirmation{}, err
	}
	c, err := scanConfirmation(t.tx.QueryRowContext(ctx, `SELECT `+confirmationCols+` FROM confirmations WHERE id = ?`, n))
	if errors.Is(err, sql.ErrNoRows) {
		return model.Confirmation{}, fmt.Errorf("%w: confirmation %q; list them with GET /api/v1/confirmations", ErrNotFound, id)
	}
	if err != nil {
		return model.Confirmation{}, fmt.Errorf("store: read confirmation %s: %w", id, err)
	}
	return c, nil
}

// CloseConfirmation moves a pending confirmation to status with why and appends confirmation_closed; one that is not
// pending is ErrNotPending and stays as it is.
func (t *Tx) CloseConfirmation(ctx context.Context, id string, status model.ConfirmStatus, why string) error {
	c, err := t.Confirmation(ctx, id)
	if err != nil {
		return err
	}
	res, err := t.tx.ExecContext(ctx, `UPDATE confirmations SET status = ?, closed_reason = ? WHERE id = ? AND status = 'pending'`,
		string(status), why, strings.TrimPrefix(id, model.ConfirmationPrefix))
	if err != nil {
		return fmt.Errorf("store: close confirmation %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return fmt.Errorf("store: close confirmation %s: %w", id, err)
		}
		return fmt.Errorf("%w: %s is %s", ErrNotPending, id, c.Status)
	}
	task, err := t.Task(ctx, c.Task)
	if err != nil {
		return err
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventConfirmationClosed, Project: task.Project, TaskID: c.Task,
		Detail: fmt.Sprintf("%s %s: %s", id, status, why)})
	return err
}

// Confirmations lists the confirmations with status, newest first, at most ConfirmationsListed. A pending one past
// its expiry counts as expired.
func (s *Store) Confirmations(ctx context.Context, status model.ConfirmStatus) ([]model.Confirmation, error) {
	where := `status = ?`
	args := []any{string(status)}
	switch status {
	case model.ConfirmPending:
		where, args = `status = 'pending' AND expires_at > ?`, []any{toDB(s.clock.Now())}
	case model.ConfirmExpired:
		where, args = `status = 'expired' OR (status = 'pending' AND expires_at <= ?)`, []any{toDB(s.clock.Now())}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+confirmationCols+` FROM confirmations WHERE `+where+
		` ORDER BY id DESC LIMIT `+strconv.Itoa(ConfirmationsListed), args...)
	if err != nil {
		return nil, fmt.Errorf("store: list the %s confirmations: %w", status, err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.Confirmation
	for rows.Next() {
		c, err := scanConfirmation(rows)
		if err != nil {
			return nil, fmt.Errorf("store: list the %s confirmations: %w", status, err)
		}
		c.Status = status
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list the %s confirmations: %w", status, err)
	}
	return out, nil
}

// ConfirmationsListed caps the confirmations Confirmations returns.
const ConfirmationsListed = 100
