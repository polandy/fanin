package milestone

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// PlaceTx sets the state of a new task of project p before it is created: a task of a planned milestone waits in
// the backlog, and so does new work without a milestone while one is open; routine work (a fix, an open PR) is
// left alone (SCENARIOS MS-4, MS-9).
func PlaceTx(ctx context.Context, tx *store.Tx, p config.Project, task *model.Task, routine bool) error {
	if task.Milestone != "" {
		if p.Milestones == nil {
			return fmt.Errorf("%w: project %q; add a milestones block with acceptance to its project file",
				ErrNotEnabled, p.Name)
		}
		m, err := joinable(ctx, tx, p.Name, task.Milestone)
		if err != nil {
			return err
		}
		if m.State == model.MilestonePlanned {
			task.State = model.TaskBacklog
		}
		return nil
	}
	if p.Milestones == nil || routine || task.State == model.TaskBacklog {
		return nil
	}
	if _, open, err := tx.OpenMilestone(ctx, p.Name); err != nil || !open {
		return err
	}
	task.State = model.TaskBacklog
	return nil
}

// JoinedTx runs after a task of an accepting milestone was created: the milestone goes back to active and its
// acceptance runs again once the new work is merged (SCENARIOS MS-11).
func JoinedTx(ctx context.Context, tx *store.Tx, task model.Task) (owner.Pending, error) {
	if task.Milestone == "" {
		return owner.Pending{}, nil
	}
	m, err := tx.Milestone(ctx, task.Milestone)
	if err != nil || m.State != model.MilestoneAccepting {
		return owner.Pending{}, err
	}
	return reopenTx(ctx, tx, m, fmt.Sprintf("task %s joined during the acceptance", task.ID))
}
