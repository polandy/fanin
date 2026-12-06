package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

const resourceColumns = `id, kind, locator, project, COALESCE(task_id, ''), COALESCE(run_id, ''), created_at,
	COALESCE(released_at, 0), last_error`

// RegisterResource records r as open before its creation; a locator registered earlier is opened again for r's task
// and run. An error means the resource must not be created (SCENARIOS SW-10).
func (s *Store) RegisterResource(ctx context.Context, r model.Resource) error {
	if _, err := model.ParseResourceKind(string(r.Kind)); err != nil {
		return fmt.Errorf("%w: resource %q: %w", ErrInvalid, r.Locator, err)
	}
	if r.Locator == "" || r.Project == "" {
		return fmt.Errorf("%w: %s resource locator %q project %q; set both", ErrInvalid, r.Kind, r.Locator, r.Project)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO resources (kind, locator, project, task_id, run_id, created_at)
		VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?) ON CONFLICT (kind, locator) DO UPDATE SET
		project = excluded.project, task_id = excluded.task_id, run_id = excluded.run_id,
		created_at = excluded.created_at, released_at = NULL, last_error = ''`,
		string(r.Kind), r.Locator, r.Project, string(r.TaskID), string(r.RunID), toDB(s.clock.Now())); err != nil {
		return fmt.Errorf("store: register %s %s of %s: %w", r.Kind, r.Locator, r.Project, err)
	}
	return nil
}

// ReleaseResource marks the resource with id removed; one released already stays as it is.
func (s *Store) ReleaseResource(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE resources SET released_at = ?, last_error = ''
		WHERE id = ? AND released_at IS NULL`, toDB(s.clock.Now()), id); err != nil {
		return fmt.Errorf("store: release resource %d: %w", id, err)
	}
	return nil
}

// ReleaseResourceAt marks the open resource of kind at locator removed; none open is nil.
func (s *Store) ReleaseResourceAt(ctx context.Context, kind model.ResourceKind, locator string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE resources SET released_at = ?, last_error = ''
		WHERE kind = ? AND locator = ? AND released_at IS NULL`, toDB(s.clock.Now()), string(kind), locator); err != nil {
		return fmt.Errorf("store: release %s %s: %w", kind, locator, err)
	}
	return nil
}

// OpenResources lists the resources of project that are not released, oldest first.
func (s *Store) OpenResources(ctx context.Context, project string) ([]model.Resource, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+resourceColumns+` FROM resources
		WHERE project = ? AND released_at IS NULL ORDER BY id`, project)
	if err != nil {
		return nil, fmt.Errorf("store: read the open resources of %s: %w", project, err)
	}
	return scanAll(rows, scanResource)
}

// ResourceCounts returns the open resources per project and kind.
func (s *Store) ResourceCounts(ctx context.Context) ([]Count, error) {
	return s.counts(ctx, "open resources per kind", `SELECT project, kind, COUNT(*) FROM resources
		WHERE released_at IS NULL GROUP BY project, kind ORDER BY project, kind`)
}

// MarkResource sets the last error of the open resource with id and returns the one it had before.
func (t *Tx) MarkResource(ctx context.Context, id int64, msg string) (string, error) {
	var prev string
	err := t.tx.QueryRowContext(ctx, `SELECT last_error FROM resources WHERE id = ? AND released_at IS NULL`,
		id).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: open resource %d; it was released or never registered", ErrNotFound, id)
	}
	if err != nil {
		return "", fmt.Errorf("store: read resource %d: %w", id, err)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE resources SET last_error = ? WHERE id = ?`, msg, id); err != nil {
		return "", fmt.Errorf("store: mark resource %d: %w", id, err)
	}
	return prev, nil
}

func scanResource(sc scanner) (model.Resource, error) {
	var r model.Resource
	var kind, task, run string
	var created, released int64
	if err := sc.Scan(&r.ID, &kind, &r.Locator, &r.Project, &task, &run, &created, &released,
		&r.LastError); err != nil {
		return model.Resource{}, fmt.Errorf("store: scan resource: %w", err)
	}
	k, err := model.ParseResourceKind(kind)
	if err != nil {
		return model.Resource{}, fmt.Errorf("store: resource %d: %w", r.ID, err)
	}
	r.Kind, r.TaskID, r.RunID = k, model.TaskID(task), model.RunID(run)
	r.CreatedAt, r.ReleasedAt = fromDB(created), fromDB(released)
	return r, nil
}
