package sched

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// pastHold is the first waiting merge no hold stops while a hold stops holder, and the stopped ones before it; nil when
// the holder is free or every waiting merge is stopped too (SCENARIOS MG-46).
func (s *MergeQueue) pastHold(ctx context.Context, holder model.MergeTurn, line model.MergeLine) (free *mergeJob,
	before []model.TaskID, err error) {
	stopped := func(id model.TaskID) (bool, error) {
		task, err := s.d.Store.Task(ctx, id)
		if err != nil {
			return false, fmt.Errorf("read task %s for its holds: %w", id, err)
		}
		_, held, err := s.d.Store.MergeHoldThrough(ctx, holder.Project, id, task.PR, task.FixLane)
		if err != nil {
			return false, fmt.Errorf("read the holds of %s: %w", id, err)
		}
		return held, nil
	}
	if held, err := stopped(holder.TaskID); err != nil || !held {
		return nil, nil, err
	}
	for _, t := range line[1:] {
		j, waits := s.host.heldMerges()[t.TaskID]
		if !waits {
			continue
		}
		if held, err := stopped(t.TaskID); err != nil {
			return nil, nil, err
		} else if !held {
			return &j, before, nil
		}
		before = append(before, t.TaskID)
	}
	return nil, nil, nil
}

// parkTurn takes the turn from task id, whose merge a hold paused; it keeps its position for the lift (SCENARIOS MG-46).
func (s *MergeQueue) parkTurn(ctx context.Context, id model.TaskID) error {
	err := s.host.transition(ctx, func(ctx context.Context, tx *store.Tx) error { return tx.ParkMergeTurn(ctx, id) })
	if err != nil {
		return fmt.Errorf("sched: park the held merge of %s: %w", id, err)
	}
	return nil
}

// retryHeld starts again every merge of project a hold paused, with a re-gate and in line order (SCENARIOS MG-4, MG-8,
// MG-46).
func (s *MergeQueue) retryHeld(ctx context.Context, project string) error {
	jobs, err := s.heldInOrder(ctx, project)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if err := s.startMerge(ctx, j.p, j.run.TaskID, true); err != nil {
			return err
		}
	}
	return nil
}

// heldInOrder are the held merges of project by their position in the merge line; one without a place comes last.
func (s *MergeQueue) heldInOrder(ctx context.Context, project string) ([]mergeJob, error) {
	turns, err := s.d.Store.MergeTurns(ctx)
	if err != nil {
		return nil, fmt.Errorf("sched: read the merge line of %s: %w", project, err)
	}
	pos := map[model.TaskID]int64{}
	for _, t := range turns {
		pos[t.TaskID] = t.Position
	}
	place := func(j mergeJob) int64 {
		if p, ok := pos[j.run.TaskID]; ok {
			return p
		}
		return math.MaxInt64
	}
	var out []mergeJob
	for _, j := range s.host.heldMerges() {
		if j.p.Name == project {
			out = append(out, j)
		}
	}
	slices.SortFunc(out, func(a, b mergeJob) int {
		return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(a.run.TaskID, b.run.TaskID))
	})
	return out, nil
}
