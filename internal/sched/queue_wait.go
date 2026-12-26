package sched

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// queueWaitWindow is how long a wait kind a task already had is not recorded again (SCENARIOS SF-31).
const queueWaitWindow = time.Minute

// recordQueueWaits appends a queue_waiting event for each queued task of p whose wait kind changed to one
// not recorded within queueWaitWindow (SCENARIOS SF-31).
// The kind is model.WaitingOf over what the liveness check read; the store keeps the last one, so a restart records nothing again.
func (s *Scheduler) recordQueueWaits(ctx context.Context, p config.Project, in model.LivenessInput,
	v model.Liveness) error {
	wi := model.WaitInput{Open: map[model.TaskID]model.Task{}, Done: map[model.TaskID]bool{},
		Skips: map[model.TaskID]model.Skip{}, Asked: map[model.TaskID]bool{}, Paused: s.stopped[p.Name],
		MaxParallel: p.MaxParallel, ActiveLimit: cmp.Or(p.MaxActivePRs, model.DefaultMaxActivePRs),
		Quota: s.quotaWaits(p.Name)}
	var queued []model.Task
	for _, t := range in.Tasks {
		switch {
		case t.State == model.TaskDone:
			wi.Done[t.ID] = true
		case t.State == model.TaskQueued:
			queued = append(queued, t)
			wi.Open[t.ID] = t
		case !t.State.Terminal():
			wi.Open[t.ID] = t
		}
	}
	if err := s.d.Store.PruneQueueWaits(ctx, p.Name); err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	if len(queued) == 0 {
		s.publishQueue(p, nil, nil, wi, nil, nil)
		return nil
	}
	for _, sk := range v.Skips {
		wi.Skips[sk.Task] = sk
	}
	qs, err := s.d.Store.OpenQuestions(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the open questions of %s: %w", p.Name, err)
	}
	for _, q := range qs {
		if q.Project == p.Name {
			wi.Asked[model.TaskID(q.TaskID)] = true
		}
	}
	if err := s.readAfterFacts(ctx, p, in.Tasks, queued, qs, &wi); err != nil {
		return err
	}
	wi.LaneHolders, wi.LaneSlots = in.LaneHolders, in.LaneSlots
	l, err := s.load(ctx, p)
	if err != nil {
		return err
	}
	wi.Slots = l.slots
	kinds, err := s.d.Store.QueueWaits(ctx, p.Name)
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	recent, err := s.d.Store.RecentQueueWaits(ctx, p.Name, s.d.Clock.Now().Add(-queueWaitWindow))
	if err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	waits := map[model.TaskID]model.Waiting{}
	for _, t := range queued {
		if w, ok := model.WaitingOf(t, wi); ok {
			waits[t.ID] = w
		}
	}
	s.publishQueue(p, in.Ready, s.overlapping(ctx, p, in.Ready, in.Open, in.FixLane), wi, queued, waits)
	for _, t := range queued {
		w, ok := waits[t.ID]
		if !ok || kinds[t.ID] == w.Kind || recent[t.ID][w.Kind] {
			continue
		}
		err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.RecordQueueWait(ctx, p.Name, t.ID, w.Kind, w.Short)
			return err
		})
		if err != nil {
			return fmt.Errorf("sched: record the wait kind %s of %s: %w", w.Kind, t.ID, err)
		}
	}
	return nil
}

// readAfterFacts adds to wi what the waits of p's queued tasks need besides p's own tasks: the after tasks of other
// projects and the hook outcome of every verified one (SCENARIOS XP-14, XP-17). tasks are all tasks of p, qs every
// open question; an unreadable answer is an error, never a state (XP-16).
func (s *Scheduler) readAfterFacts(ctx context.Context, p config.Project, tasks, queued []model.Task,
	qs []model.OwnerQuestion, wi *model.WaitInput) error {
	ends, outside, err := s.afterEnds(ctx, tasks, queued)
	if err != nil {
		return err
	}
	var verified []model.TaskID
	for _, t := range queued {
		for _, dep := range t.AfterVerified {
			verified = append(verified, ends[dep].ID)
		}
	}
	hooks, err := s.d.Store.HookOutcomesOf(ctx, verified)
	if err != nil {
		return fmt.Errorf("sched: read the hook outcomes for the waits of %s: %w", p.Name, err)
	}
	wi.Hooks = map[model.TaskID]model.HookOutcome{}
	for dep, end := range ends {
		if out, ok := hooks[end.ID]; ok {
			wi.Hooks[dep] = out
		}
	}
	if len(outside) == 0 {
		return nil
	}
	pauses, err := s.d.Store.Pauses(ctx)
	if err != nil {
		return fmt.Errorf("sched: read the pauses for the waits of %s: %w", p.Name, err)
	}
	wi.Foreign = make(map[model.TaskID]model.ForeignTask, len(outside))
	src := s.foreignSource(ctx, pauses, qs)
	for _, dep := range outside {
		if ends[dep].State == model.TaskDone {
			wi.Done[dep] = true
		}
		if ends[dep].Project == p.Name {
			continue
		}
		f, err := model.NewForeignTask(ends[dep], src)
		if err != nil {
			return fmt.Errorf("sched: %w", err)
		}
		f.Hook = wi.Hooks[dep]
		wi.Foreign[dep] = f
	}
	return nil
}

// afterEnds maps the ID of each of tasks to its task, and each after ID outside them, listed in outside, to the task
// at the end of its superseded_by chain.
func (s *Scheduler) afterEnds(ctx context.Context, tasks, queued []model.Task) (ends map[model.TaskID]model.Task,
	outside []model.TaskID, err error) {
	ends = make(map[model.TaskID]model.Task, len(tasks))
	for _, t := range tasks {
		ends[t.ID] = t
	}
	for _, t := range queued {
		for _, dep := range t.After {
			if _, ok := ends[dep]; ok {
				continue
			}
			end, err := s.afterEnd(ctx, dep)
			if err != nil {
				return nil, nil, fmt.Errorf("sched: read task %s, which %s waits for: %w", dep, t.ID, err)
			}
			ends[dep], outside = end, append(outside, dep)
		}
	}
	return ends, outside, nil
}

// afterEnd reads the task at the end of the superseded_by chain from after task id.
func (s *Scheduler) afterEnd(ctx context.Context, id model.TaskID) (model.Task, error) {
	return model.ResolveAfter(id, func(id model.TaskID) (model.Task, error) { return s.d.Store.TaskRef(ctx, id) })
}

// foreignSource is what model.NewForeignTask reads from the store.
func (s *Scheduler) foreignSource(ctx context.Context, pauses []store.Pause,
	qs []model.OwnerQuestion) model.ForeignSource {
	asked := make(map[model.TaskID]bool, len(qs))
	for _, q := range qs {
		asked[model.TaskID(q.TaskID)] = true
	}
	return model.ForeignSource{Asked: asked,
		Pause: func(project string) (time.Time, bool) {
			i := slices.IndexFunc(pauses, func(x store.Pause) bool { return x.Project == project })
			if i < 0 {
				return time.Time{}, false
			}
			return pauses[i].ResumeAt, true
		},
		MergesStopped: func(t model.Task) (bool, error) {
			_, stopped, err := s.d.Store.MergeHold(ctx, t.Project, t.ID, t.PR)
			if err != nil {
				return false, fmt.Errorf("read the merge holds of %s: %w", t.Project, err)
			}
			return stopped, nil
		},
		End: func(id model.TaskID) (model.Task, error) { return s.afterEnd(ctx, id) },
		Hook: func(id model.TaskID) (model.HookOutcome, error) {
			out, err := s.d.Store.HookOutcomesOf(ctx, []model.TaskID{id})
			if err != nil {
				return "", fmt.Errorf("read the hook outcome of %s: %w", id, err)
			}
			return out[id], nil
		},
	}
}
