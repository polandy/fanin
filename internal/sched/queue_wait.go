package sched

import (
	"cmp"
	"context"
	"fmt"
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
