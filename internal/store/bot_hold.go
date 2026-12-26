package store

import (
	"context"
	"fmt"
	"time"
)

// BotHold is the auto-merge setting of a bot PR that fanind switched off for a hold and restores on the lift
// (SCENARIOS MG-38).
type BotHold struct {
	Project string
	PR      int
	// Method is the forge's merge method, such as SQUASH.
	Method string
	// Subject and Body are the commit message the setting carried; nil leaves it to the forge.
	Subject, Body *string
	HeldAt        time.Time
}

// SaveBotHold stores the setting of h's PR, replacing an earlier one, stamped with the transaction time.
func (t *Tx) SaveBotHold(ctx context.Context, h BotHold) error {
	if h.Project == "" || h.PR <= 0 || h.Method == "" {
		return fmt.Errorf("%w: bot hold of project %q PR %d method %q; set all three", ErrInvalid, h.Project, h.PR,
			h.Method)
	}
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO bot_holds (project, pr, method, subject, body, held_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (project, pr) DO UPDATE SET method = excluded.method,
		subject = excluded.subject, body = excluded.body, held_at = excluded.held_at`, h.Project, h.PR, h.Method,
		h.Subject, h.Body, toDB(t.now)); err != nil {
		return fmt.Errorf("store: save the bot hold of project %q PR %d: %w", h.Project, h.PR, err)
	}
	return nil
}

// DropBotHold deletes the setting of one PR; a PR without one is no error.
func (t *Tx) DropBotHold(ctx context.Context, project string, pr int) error {
	if _, err := t.tx.ExecContext(ctx, `DELETE FROM bot_holds WHERE project = ? AND pr = ?`, project, pr); err != nil {
		return fmt.Errorf("store: drop the bot hold of project %q PR %d: %w", project, pr, err)
	}
	return nil
}

// BotHolds returns the settings fanind owes the bot PRs of project, by PR number.
func (s *Store) BotHolds(ctx context.Context, project string) ([]BotHold, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project, pr, method, subject, body, held_at FROM bot_holds
		WHERE project = ? ORDER BY pr`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the bot holds of project %q: %w", project, err)
	}
	return scanAll(rows, func(sc scanner) (BotHold, error) {
		var (
			h  BotHold
			at int64
		)
		err := sc.Scan(&h.Project, &h.PR, &h.Method, &h.Subject, &h.Body, &at)
		h.HeldAt = fromDB(at)
		return h, err
	})
}
