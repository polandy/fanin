package store

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
)

// SetTaskBranch stores the branch a task continues on, so the next run's worktree is prepared on it; it appends no
// event and leaves the revision alone.
func (t *Tx) SetTaskBranch(ctx context.Context, id model.TaskID, branch string) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE tasks SET branch = ? WHERE id = ?`, branch, string(id))
	if err != nil {
		return fmt.Errorf("store: set branch of task %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return fmt.Errorf("store: set branch of task %q: %w", id, err)
		}
		return fmt.Errorf("%w: task %q", ErrNotFound, id)
	}
	return nil
}

// SetRunBranch stores the branch the run's worker named; it appends no event.
func (t *Tx) SetRunBranch(ctx context.Context, id model.RunID, branch string) error {
	return t.setRun(ctx, id, "branch", `UPDATE runs SET branch = ? WHERE id = ?`, branch, string(id))
}
