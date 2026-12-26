package sched

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// liveHolderStates are the states of a PR holder that moves or, queued, carries its own budget (SCENARIOS WD-38).
var liveHolderStates = []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating}

// waitEnd is what a blocked queued task waits on: without a task it is nothing, left since since; an empty state is
// an unknown task.
type waitEnd struct {
	task  model.TaskID
	state model.TaskState
	// ceiling says the wait is the parked PR ceiling, which names no task.
	ceiling bool
	// live says the wait moves; since is when the task last changed its state.
	live  bool
	since time.Time
}

func endOf(t model.Task, live bool) waitEnd {
	return waitEnd{task: t.ID, state: t.State, live: live, since: stateSince(t)}
}

// livePredecessor is the first after task of t that is not done, superseded ones resolved; an unknown one is not live.
func (s *Scheduler) livePredecessor(ctx context.Context, t model.Task) (waitEnd, error) {
	var left time.Time
	for _, id := range t.After {
		pred, err := s.afterEnd(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return waitEnd{task: id}, nil
		case err != nil:
			return waitEnd{}, fmt.Errorf("sched: read after task %s of %s for its state budget: %w", id, t.ID, err)
		case pred.State != model.TaskDone:
			return endOf(pred, slices.Contains(livePredStates, pred.State)), nil
		}
		left = later(left, stateSince(pred))
	}
	return waitEnd{since: left}, nil
}

// activeHolder is a live PR holder that blocks t, else the first stuck one by task id; without one, when the last left.
func (s *Scheduler) activeHolder(ctx context.Context, p config.Project, t model.Task) (waitEnd, error) {
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return waitEnd{}, err
	}
	held := open
	if open = model.Blocking(t, held, limits(p)); len(open) == 0 {
		return s.holderLeft(ctx, p, t, held)
	}
	slices.SortFunc(open, func(a, b model.OpenPR) int { return cmp.Compare(a.Task, b.Task) })
	var stuck waitEnd
	for _, o := range open {
		holder, err := s.d.Store.Task(ctx, o.Task)
		if err != nil {
			return waitEnd{}, fmt.Errorf("sched: read PR holder %s of %s for its state budget: %w", o.Task, t.ID, err)
		}
		// A parked holder waits on a trigger, so it is only ever the stuck end.
		if o.Class != model.ClassParked && slices.Contains(liveHolderStates, holder.State) {
			return endOf(holder, true), nil
		}
		if stuck.task == "" {
			stuck = endOf(holder, false)
		}
	}
	return stuck, nil
}

// releasingStates are the states of a task that merged, ended or parked; a parked one may hold no PR any more.
var releasingStates = []model.TaskState{model.TaskPostMerge, model.TaskFailed, model.TaskDone, model.TaskCanceled,
	model.TaskPaused, model.TaskNeedsOwner}

// idleStates are the states a started task may wait in without holding a PR; one that never ran blocked nothing.
var idleStates = []model.TaskState{model.TaskQueued, model.TaskBacklog}

// holderLeft is the end of an active_pr wait nothing blocks: since is when another task last ended, merged or parked,
// a started one was queued again or put back, or an active hold was set.
func (s *Scheduler) holderLeft(ctx context.Context, p config.Project, t model.Task,
	held []model.OpenPR) (waitEnd, error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return waitEnd{}, fmt.Errorf("sched: read what %s waited on for its state budget: %w", t.ID, err)
	}
	holds, err := s.d.Store.Holds(ctx, p.Name)
	if err != nil {
		return waitEnd{}, fmt.Errorf("sched: read the holds for the state budget of %s: %w", t.ID, err)
	}
	var end waitEnd
	var idle []model.Task
	for _, o := range tasks {
		parked := slices.ContainsFunc(held, func(h model.OpenPR) bool {
			return h.Task == o.ID && h.Class == model.ClassParked
		})
		switch {
		case o.ID == t.ID:
		case parked || slices.Contains(releasingStates, o.State):
			end.since = later(end.since, stateSince(o))
		case slices.Contains(idleStates, o.State):
			idle = append(idle, o)
		}
	}
	if end.since, err = s.startedSince(ctx, idle, end.since); err != nil {
		return waitEnd{}, fmt.Errorf("sched: read what %s waited on for its state budget: %w", t.ID, err)
	}
	for _, h := range holds {
		end.since = later(end.since, h.CreatedAt)
	}
	return end, nil
}

// startedSince is since, moved to the newest state change of a task of tasks that has a run.
func (s *Scheduler) startedSince(ctx context.Context, tasks []model.Task, since time.Time) (time.Time, error) {
	tasks = slices.DeleteFunc(tasks, func(t model.Task) bool { return !stateSince(t).After(since) })
	ids := make([]model.TaskID, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	runs, err := s.d.Store.RunsOf(ctx, ids)
	if err != nil {
		return time.Time{}, fmt.Errorf("sched: read the runs of the waiting tasks: %w", err)
	}
	for _, t := range tasks {
		if len(runs[t.ID]) > 0 {
			since = later(since, stateSince(t))
		}
	}
	return since, nil
}

// queuedAfter lists the queued tasks whose budget a change of id in project can start or stop: those that wait after
// id or the task it stands for, in any project, and those behind the active PR of project, whose holder is not
// recorded. An empty id names no task.
func (s *Scheduler) queuedAfter(ctx context.Context, project string, id model.TaskID) ([]model.Task, error) {
	end, err := s.resolvedID(ctx, id)
	if err != nil {
		return nil, err
	}
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the open tasks for the waiters on %s: %w", id, err)
	}
	kinds, err := s.d.Store.QueueWaits(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("sched: %w", err)
	}
	var out []model.Task
	for _, t := range tasks {
		if t.State != model.TaskQueued || t.ID == id {
			continue
		}
		waits := t.Project == project && kinds[t.ID] == model.WaitActivePR || slices.Contains(t.After, id)
		for i := 0; id != "" && !waits && i < len(t.After); i++ {
			got, err := s.resolvedID(ctx, t.After[i])
			if err != nil {
				return nil, err
			}
			waits = got == end
		}
		if waits {
			out = append(out, t)
		}
	}
	return out, nil
}

// brokenChain reports an error of a damaged superseded_by chain, which only concerns the tasks behind it.
func brokenChain(err error) bool {
	return errors.Is(err, model.ErrSupersedeCycle) || errors.Is(err, model.ErrSupersedeTooLong)
}

// resolvedID is the end of the superseded_by chain from id; an unknown id stands for itself.
func (s *Scheduler) resolvedID(ctx context.Context, id model.TaskID) (model.TaskID, error) {
	if id == "" {
		return "", nil
	}
	t, err := s.afterEnd(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return id, nil
	}
	if err != nil {
		return "", fmt.Errorf("sched: resolve %s for the state budget: %w", id, err)
	}
	return t.ID, nil
}
