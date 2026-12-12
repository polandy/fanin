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

// SetTaskPR stores the PR a task continues; it appends no event and leaves the revision alone.
func (t *Tx) SetTaskPR(ctx context.Context, id model.TaskID, pr int) error {
	res, err := t.tx.ExecContext(ctx, `UPDATE tasks SET pr = ? WHERE id = ?`, pr, string(id))
	if err != nil {
		return fmt.Errorf("store: set PR of task %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return fmt.Errorf("store: set PR of task %q: %w", id, err)
		}
		return fmt.Errorf("%w: task %q", ErrNotFound, id)
	}
	return nil
}

// SetRunTail stores the worker's pane tail at its latest stop; it appends no event (SCENARIOS AW-12).
func (t *Tx) SetRunTail(ctx context.Context, id model.RunID, tail string) error {
	if run, err := readRun(ctx, t.tx, id); err == nil && run.State.Terminal() {
		tail = model.LastLines(tail, model.RunTailLines)
	}
	return t.setRun(ctx, id, "tail", `UPDATE runs SET tail = ? WHERE id = ?`, tail, string(id))
}

// SetRunBranch stores the branch the run's worker named; it appends no event.
func (t *Tx) SetRunBranch(ctx context.Context, id model.RunID, branch string) error {
	return t.setRun(ctx, id, "branch", `UPDATE runs SET branch = ? WHERE id = ?`, branch, string(id))
}
