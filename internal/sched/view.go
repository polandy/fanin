package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// projectView is one read of a project's tasks and of the runs of its unfinished ones (SCENARIOS SQ-36). It is
// read-only, as every reader of a step shares it: a caller that sorts or changes tasks copies them first. It is only
// as fresh as its read: a caller that writes between two uses asks for the view again.
type projectView struct {
	tasks []model.Task
	runs  map[model.TaskID][]model.Run
}

// viewAt is a view read when the store's WriteCount was writes.
type viewAt struct {
	writes uint64
	v      projectView
}

// slotsAt are the slots of a project's ended tasks read when the store's WriteCount was writes.
type slotsAt struct {
	writes uint64
	slots  []int
}

// startsAt are the start now tasks of every project read when the store's WriteCount was writes.
type startsAt struct {
	writes uint64
	read   bool
	tasks  map[model.TaskID]bool
}

// view returns p's tasks and the runs of the unfinished ones, read again only once the store committed a write
// (SCENARIOS SQ-52). Only the loop goroutine calls it; any other caller uses readView.
func (s *Scheduler) view(ctx context.Context, p config.Project) (projectView, error) {
	// Counted before the read: a write that commits during it makes the kept view stale, never fresh.
	writes := s.d.Store.WriteCount()
	if at, ok := s.views[p.Name]; ok && at.writes == writes {
		return at.v, nil
	}
	v, err := readView(ctx, s.d.Store, p)
	if err != nil {
		return projectView{}, err
	}
	if s.views == nil {
		s.views = map[string]viewAt{}
	}
	s.views[p.Name] = viewAt{writes: writes, v: v}
	return v, nil
}

// startNows returns the start now tasks of every project, kept as long as a view; the result is read-only.
func (s *Scheduler) startNows(ctx context.Context) (map[model.TaskID]bool, error) {
	writes := s.d.Store.WriteCount()
	if s.starts.read && s.starts.writes == writes {
		return s.starts.tasks, nil
	}
	tasks, err := s.d.Store.StartNowTasks(ctx, "")
	if err != nil {
		return nil, fmt.Errorf("sched: read the start now tasks: %w", err)
	}
	s.starts = startsAt{writes: writes, read: true, tasks: tasks}
	return tasks, nil
}

// readView reads p's tasks from st in one query and the runs of the unfinished ones in a second.
func readView(ctx context.Context, st *store.Store, p config.Project) (projectView, error) {
	tasks, err := st.ProjectTasks(ctx, p.Name)
	if err != nil {
		return projectView{}, fmt.Errorf("sched: read the tasks of %s: %w", p.Name, err)
	}
	var live []model.TaskID
	for _, t := range tasks {
		if !t.State.Terminal() {
			live = append(live, t.ID)
		}
	}
	runs, err := st.RunsOf(ctx, live)
	if err != nil {
		return projectView{}, fmt.Errorf("sched: read the runs of the tasks of %s: %w", p.Name, err)
	}
	return projectView{tasks: tasks, runs: runs}, nil
}

// openPRs returns the PRs the project's started, unmerged tasks hold, each with its class and, for a parked one,
// its reason and unpark trigger (SCENARIOS CH-8). It reads the store itself, so a caller off the loop may use it.
func (s *Admission) openPRs(ctx context.Context, p config.Project) ([]model.OpenPR, error) {
	v, err := readView(ctx, s.d.Store, p)
	if err != nil {
		return nil, err
	}
	return s.openPRsOf(ctx, p, v)
}
