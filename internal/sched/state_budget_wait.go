package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// errWaitCycle is a chain of after tasks that comes back to itself; it has no end to judge (SCENARIOS WD-28).
var errWaitCycle = errors.New("sched: after tasks wait on each other")

// liveHolderStates are the states of a PR holder that moves or, queued, carries its own budget; a holder that waits on
// the owner is not live, since its waiters are what the owner would not see (SCENARIOS WD-28).
var liveHolderStates = []model.TaskState{model.TaskQueued, model.TaskRunning, model.TaskGating, model.TaskPostMerge}

// waitEnd is what a blocked queued task waits on, with superseded tasks resolved to their replacement.
type waitEnd struct {
	// id is the task waited on, empty when none is known; state is its state, empty for an unknown task.
	id    model.TaskID
	state model.TaskState
	// since is when the end last moved.
	since time.Time
	// live says the end moves or carries its own budget or owner question; follows that an older task waits on the
	// same holder and is the head of the chain.
	live, follows bool
	// behind is the waiter a queued holder itself waits on: a deadlock. reason is why a parked holder waits.
	behind model.TaskID
	reason string
}

// String is the end and what it waits for, for the budget question.
func (e waitEnd) String() string {
	id := string(e.id)
	switch {
	case e.behind != "":
		return fmt.Sprintf("%s, which is itself queued behind %s", id, e.behind)
	case e.state == "":
		return id + ", which is unknown"
	case e.reason != "":
		return fmt.Sprintf("%s, which is %s: %s", id, e.state, e.reason)
	}
	switch e.state {
	case model.TaskNeedsOwner, model.TaskPaused:
		return fmt.Sprintf("%s, which is %s and waits for you", id, e.state)
	case model.TaskFailed, model.TaskCanceled:
		return fmt.Sprintf("%s, which is %s and has no replacement", id, e.state)
	case model.TaskBacklog:
		return id + ", which is in the backlog and waits to be queued"
	}
	return fmt.Sprintf("%s, which is %s", id, e.state)
}

// waitEndOf is what queued task t with the recorded wait kind waits on; the parked ceiling and the other kinds have
// none. An unreadable or cyclic chain is an error, never live.
func (s *Scheduler) waitEndOf(ctx context.Context, p config.Project, t model.Task, kind model.WaitKind) (waitEnd, error) {
	switch kind {
	case model.WaitPredecessor:
		return s.predecessorEnd(ctx, t)
	case model.WaitActivePR:
		return s.holderEnd(ctx, p, t)
	}
	return waitEnd{}, nil
}

// budgetAfterEnd reads the task after id stands for: the end of its superseded_by chain (SCENARIOS CH-17). ok is false for
// an unknown task.
func (s *Scheduler) budgetAfterEnd(ctx context.Context, id model.TaskID) (model.Task, bool, error) {
	end, err := s.d.Store.ResolveAfter(ctx, id)
	if err == nil {
		var t model.Task
		if t, err = s.d.Store.TaskRef(ctx, end); err == nil {
			return t, true, nil
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		return model.Task{}, false, nil
	}
	return model.Task{}, false, fmt.Errorf("sched: resolve after task %s for the state budget: %w", id, err)
}

// firstOpenAfter reads the first after task of t that is not done; id is empty when all are, ok false when it is
// unknown.
func (s *Scheduler) firstOpenAfter(ctx context.Context, t model.Task) (id model.TaskID, pred model.Task, ok bool, err error) {
	for _, dep := range t.After {
		pred, ok, err := s.budgetAfterEnd(ctx, dep)
		switch {
		case err != nil:
			return "", model.Task{}, false, err
		case !ok:
			return dep, model.Task{}, false, nil
		case pred.State != model.TaskDone:
			return pred.ID, pred, true, nil
		}
	}
	return "", model.Task{}, false, nil
}

// queuedBehind reports whether the chain of first open after tasks of queued task t reaches target. A chain that
// comes back to itself without it is errWaitCycle.
func (s *Scheduler) queuedBehind(ctx context.Context, t model.Task, target model.TaskID) (bool, error) {
	seen := map[model.TaskID]bool{}
	for cur := t; cur.State == model.TaskQueued; {
		if seen[cur.ID] {
			return false, fmt.Errorf("%w: %s; drop one wait with fanin task release", errWaitCycle, cur.ID)
		}
		seen[cur.ID] = true
		_, next, ok, err := s.firstOpenAfter(ctx, cur)
		if err != nil || !ok {
			return false, err
		}
		if next.ID == target {
			return true, nil
		}
		cur = next
	}
	return false, nil
}

// predecessorEnd is the first after task of t that is not done; an unknown one is not live.
func (s *Scheduler) predecessorEnd(ctx context.Context, t model.Task) (waitEnd, error) {
	id, pred, ok, err := s.firstOpenAfter(ctx, t)
	if err != nil || !ok {
		return waitEnd{id: id}, err
	}
	if _, err := s.queuedBehind(ctx, t, ""); err != nil {
		return waitEnd{}, err
	}
	return waitEnd{id: id, state: pred.State, since: stateSince(pred), live: slices.Contains(livePredStates, pred.State)}, nil
}

// holderEnd is the task whose PR keeps t waiting; empty when the limits admit t by now.
func (s *Scheduler) holderEnd(ctx context.Context, p config.Project, t model.Task) (waitEnd, error) {
	open, err := s.openPRs(ctx, p)
	if err != nil {
		return waitEnd{}, err
	}
	fixes, err := s.fixLane(ctx, p)
	if err != nil {
		return waitEnd{}, err
	}
	holderOf := func(t model.Task) model.OpenPR { return model.Admit(t, open, limits(p), fixes[t.ID]).Wait }
	wait := holderOf(t)
	if wait.Task == "" {
		return waitEnd{}, nil
	}
	holder, err := s.d.Store.Task(ctx, wait.Task)
	if err != nil {
		return waitEnd{}, fmt.Errorf("sched: read PR holder %s of %s for its state budget: %w", wait.Task, t.ID, err)
	}
	end := waitEnd{id: holder.ID, state: holder.State, since: stateSince(holder),
		live: slices.Contains(liveHolderStates, holder.State)}
	if holder.State == model.TaskQueued {
		locked, err := s.queuedBehind(ctx, holder, t.ID)
		if err != nil {
			return waitEnd{}, err
		}
		if locked {
			end.live, end.behind = false, t.ID
		}
		return end, nil
	}
	if end.live {
		return end, nil
	}
	if wait.Unpark != model.UnparkOwner {
		end.reason = wait.Reason
		fixing, moved, err := s.fixOf(ctx, p, holder.ID)
		if err != nil {
			return waitEnd{}, err
		}
		end.live, end.since = fixing, later(end.since, moved)
	}
	waiters, err := s.activeWaiters(ctx, p.Name)
	if err != nil {
		return waitEnd{}, err
	}
	first := slices.IndexFunc(waiters, func(w model.Task) bool { return w.ID == t.ID || holderOf(w).Task == holder.ID })
	end.follows = first >= 0 && waiters[first].ID != t.ID
	return end, nil
}

// fixOf reports whether a fix task that parked task id waits on moves, and when one last changed its state.
func (s *Scheduler) fixOf(ctx context.Context, p config.Project, id model.TaskID) (bool, time.Time, error) {
	tasks, err := s.d.Store.ProjectTasks(ctx, p.Name)
	if err != nil {
		return false, time.Time{}, fmt.Errorf("sched: read the fix tasks of %s: %w", p.Name, err)
	}
	var live bool
	var moved time.Time
	for _, t := range tasks {
		if !t.FixLane || t.ID == id {
			continue
		}
		targets, err := s.d.Store.FixWaiters(ctx, t.ID)
		if err != nil {
			return false, time.Time{}, fmt.Errorf("sched: read the targets of fix task %s: %w", t.ID, err)
		}
		if slices.Contains(targets, id) {
			live = live || slices.Contains(liveHolderStates, t.State)
			moved = later(moved, stateSince(t))
		}
	}
	return live, moved, nil
}

// activeWaiters lists the queued tasks of project whose recorded wait is the active PR limit, oldest first.
func (s *Scheduler) activeWaiters(ctx context.Context, project string) ([]model.Task, error) {
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the open tasks of %s: %w", project, err)
	}
	kinds, err := s.d.Store.QueueWaits(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("sched: %w", err)
	}
	return slices.DeleteFunc(tasks, func(t model.Task) bool {
		return t.Project != project || t.State != model.TaskQueued || kinds[t.ID] != model.WaitActivePR
	}), nil
}

// waitersOn lists the queued tasks of project whose budget a state change or supersede of id can start or stop: those
// that wait on id or on the task it stands for, and those behind the active PR, whose holder is not recorded. A
// waiter whose own chain cannot be read is listed too, so its arm fails and is owed.
func (s *Scheduler) waitersOn(ctx context.Context, project string, id model.TaskID) ([]model.TaskID, error) {
	end, err := s.d.Store.ResolveAfter(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("sched: resolve %s for its waiters: %w", id, err)
	}
	tasks, err := s.d.Store.OpenTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the open tasks for the waiters on %s: %w", id, err)
	}
	kinds, err := s.d.Store.QueueWaits(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("sched: %w", err)
	}
	var out []model.TaskID
	for _, t := range tasks {
		if t.Project != project || t.State != model.TaskQueued || t.ID == id {
			continue
		}
		if kinds[t.ID] == model.WaitActivePR || slices.ContainsFunc(t.After, func(dep model.TaskID) bool {
			got, err := s.d.Store.ResolveAfter(ctx, dep)
			return got == end || err != nil && !errors.Is(err, store.ErrNotFound)
		}) {
			out = append(out, t.ID)
		}
	}
	return out, nil
}
