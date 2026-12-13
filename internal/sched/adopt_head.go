package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// adoptHead records the PR's head as the run's branch and, when the run had another branch and the next run's
// worktree would not be on the head, as the task's, so a worker that opened its PR from a new branch is resumed there (SCENARIOS GH-31).
func (s *Scheduler) adoptHead(ctx context.Context, p config.Project, run model.Run, task model.Task, head string) error {
	setRun := run.Branch != head
	tree, ok, err := s.treeFor(ctx, p, task, run.Hint)
	if err != nil {
		return err
	}
	setTask := ok && task.Branch == "" && run.Branch != "" && tree.Branch != head
	if !setRun && !setTask {
		return nil
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if setRun {
			if err := tx.SetRunBranch(ctx, run.ID, head); err != nil {
				return err
			}
		}
		if setTask {
			return tx.SetTaskBranch(ctx, task.ID, head)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: adopt the head of %s: %w", run.ID, err)
	}
	return nil
}
