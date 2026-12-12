package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// projectView is one read of a project's tasks and of the runs of its unfinished ones (SCENARIOS SQ-36). It is
// only as fresh as its read: a caller that writes between two uses reads again.
type projectView struct {
	tasks []model.Task
	runs  map[model.TaskID][]model.Run
}

// view reads p's tasks in one query and the runs of the unfinished ones in a second.
func (s *Scheduler) view(ctx context.Context, p config.Project) (projectView, error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return projectView{}, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	var live []model.TaskID
	for _, t := range tasks {
		if !t.State.Terminal() {
			live = append(live, t.ID)
		}
	}
	runs, err := s.d.Store.RunsOf(ctx, live)
	if err != nil {
		return projectView{}, fmt.Errorf("sched: read the runs of the tasks of %s: %w", p.Name, err)
	}
	return projectView{tasks: tasks, runs: runs}, nil
}
