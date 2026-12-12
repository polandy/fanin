package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/model"
)

// The details of the drain events a deploy drain appends (see SCENARIOS DP-17).
const (
	// DeployDrainExpired is the detail of the drain_ended event of a drain that reached its deadline.
	DeployDrainExpired = "expired"
	// deployDrainStartedDetail is the detail of the drain_started event of a deploy drain.
	deployDrainStartedDetail = "deploy drain: no new spawns, no auto answers, no auto resumes until %s"
)

// DeployDrain is the daemon-owned drain of a deploy: from Since to Until no worker spawns and nothing answers or
// resumes by itself.
type DeployDrain struct {
	Since, Until time.Time
}

// StartDeployDrain drains until span after the store's now and appends drain_started. A drain already on keeps its
// start and moves its deadline; a span of zero or less is refused (see SCENARIOS DP-17).
func (t *Tx) StartDeployDrain(ctx context.Context, span time.Duration) (DeployDrain, error) {
	if span <= 0 {
		return DeployDrain{}, fmt.Errorf("%w: deploy drain for %s; give a duration above zero, e.g. 2h", ErrInvalid, span)
	}
	until := t.now.Add(span)
	if _, err := t.tx.ExecContext(ctx, `INSERT INTO deploy_drain (id, started_at, ends_at) VALUES (1, ?, ?)
		ON CONFLICT (id) DO UPDATE SET ends_at = excluded.ends_at`, toDB(t.now), toDB(until)); err != nil {
		return DeployDrain{}, fmt.Errorf("store: start the deploy drain: %w", err)
	}
	if _, err := t.AppendEvent(ctx, model.Event{Type: model.EventDrainStarted,
		Detail: fmt.Sprintf(deployDrainStartedDetail, until.UTC().Format(time.RFC3339))}); err != nil {
		return DeployDrain{}, err
	}
	var started int64
	if err := t.tx.QueryRowContext(ctx, `SELECT started_at FROM deploy_drain WHERE id = 1`).Scan(&started); err != nil {
		return DeployDrain{}, fmt.Errorf("store: read the deploy drain: %w", err)
	}
	return DeployDrain{Since: fromDB(started), Until: until}, nil
}

// EndDeployDrain lifts the deploy drain and appends drain_ended with detail; without a drain it writes nothing.
func (t *Tx) EndDeployDrain(ctx context.Context, detail string) error {
	res, err := t.tx.ExecContext(ctx, `DELETE FROM deploy_drain WHERE id = 1`)
	if err != nil {
		return fmt.Errorf("store: end the deploy drain: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: end the deploy drain: %w", err)
	}
	if n == 0 {
		return nil
	}
	_, err = t.AppendEvent(ctx, model.Event{Type: model.EventDrainEnded, Detail: detail})
	return err
}

// DeployDrain reads the deploy drain; on is false when there is none.
func (s *Store) DeployDrain(ctx context.Context) (d DeployDrain, on bool, err error) {
	var since, until int64
	err = s.db.QueryRowContext(ctx, `SELECT started_at, ends_at FROM deploy_drain WHERE id = 1`).Scan(&since, &until)
	if errors.Is(err, sql.ErrNoRows) {
		return DeployDrain{}, false, nil
	}
	if err != nil {
		return DeployDrain{}, false, fmt.Errorf("store: read the deploy drain: %w", err)
	}
	return DeployDrain{Since: fromDB(since), Until: fromDB(until)}, true, nil
}
