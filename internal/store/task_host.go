package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// PlaceTask keeps host as the host of task id; a task that keeps another one is ErrHostKept, for a task moves only
// after its worktree is gone. It appends no event and leaves the revision alone (SCENARIOS LD-14).
func (t *Tx) PlaceTask(ctx context.Context, id model.TaskID, host string) error {
	if host == "" {
		return fmt.Errorf("%w: task %q placed on no host; name the host, %q for this one", ErrInvalid, id, "local")
	}
	var kept string
	if err := t.tx.QueryRowContext(ctx, `SELECT host FROM tasks WHERE id = ?`, string(id)).Scan(&kept); err != nil {
		return notFound(err, "task", string(id))
	}
	if kept == host {
		return nil
	}
	if kept != "" {
		return fmt.Errorf("%w: task %q is on %q, not %q; remove its worktree there first", ErrHostKept, id, kept, host)
	}
	if _, err := t.tx.ExecContext(ctx, `UPDATE tasks SET host = ? WHERE id = ?`, host, string(id)); err != nil {
		return fmt.Errorf("store: place task %q on %q: %w", id, host, err)
	}
	return nil
}

// releaseHost clears the host of the task of the resource just released once no worktree and no local branch of it
// is left there (SCENARIOS LD-14).
const releaseHost = `UPDATE tasks SET host = '' WHERE host != '' AND id = (SELECT task_id FROM resources
	WHERE id = ? AND kind IN ('worktree', 'local_branch')) AND NOT EXISTS (SELECT 1 FROM resources r
	WHERE r.task_id = tasks.id AND r.kind IN ('worktree', 'local_branch') AND r.released_at IS NULL)`

// release marks the open resource that where selects released and lets go of its task's host with it.
func (s *Store) release(ctx context.Context, where string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	err = tx.QueryRowContext(ctx, `UPDATE resources SET released_at = ?, last_error = ''
		WHERE released_at IS NULL AND `+where+` RETURNING id`, append([]any{toDB(s.clock.Now())}, args...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, releaseHost, id); err != nil {
		return err
	}
	return tx.Commit()
}

// TreeOwner reads the task whose open worktree is dir or holds it; false when none does (SCENARIOS LD-14).
func (s *Store) TreeOwner(ctx context.Context, dir string) (model.Task, bool, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT task_id FROM resources WHERE kind = 'worktree' AND released_at IS NULL
		AND task_id IS NOT NULL AND (locator = ?1 OR substr(?1, 1, length(locator) + 1) = locator || '/')
		ORDER BY length(locator) DESC LIMIT 1`, dir).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Task{}, false, nil
	}
	if err != nil {
		return model.Task{}, false, fmt.Errorf("store: read the task of worktree %s: %w", dir, err)
	}
	task, err := s.Task(ctx, model.TaskID(id))
	if err != nil {
		return model.Task{}, false, err
	}
	return task, true, nil
}

// BranchHost reads the host of the task of project other than self that has branch in an open worktree, "" when none
// has (SCENARIOS LD-14).
func (s *Store) BranchHost(ctx context.Context, project, branch string, self model.TaskID) (string, error) {
	var host string
	err := s.db.QueryRowContext(ctx, `SELECT t.host FROM tasks t JOIN resources r ON r.task_id = t.id
		AND r.kind = 'worktree' AND r.released_at IS NULL WHERE t.project = ?1 AND t.id != ?3 AND t.host != ''
		AND (t.branch = ?2 OR EXISTS (SELECT 1 FROM runs u WHERE u.task_id = t.id AND u.branch = ?2)
		OR EXISTS (SELECT 1 FROM resources b WHERE b.task_id = t.id AND b.kind = 'local_branch'
		AND b.released_at IS NULL AND substr(b.locator, -length(?2) - 1) = ':' || ?2))
		ORDER BY r.id DESC LIMIT 1`, project, branch, string(self)).Scan(&host)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: read the host of branch %s of %s: %w", branch, project, err)
	}
	return host, nil
}

// TaskHosts lists each host a task keeps once, sorted (SCENARIOS LD-14).
func (s *Store) TaskHosts(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT host FROM tasks WHERE host != '' ORDER BY host`)
	if err != nil {
		return nil, fmt.Errorf("store: read the hosts of the tasks: %w", err)
	}
	return scanAll(rows, func(sc scanner) (string, error) {
		var h string
		return h, sc.Scan(&h)
	})
}
