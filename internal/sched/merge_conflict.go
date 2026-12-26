package sched

import (
	"context"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// conflictRun answers a merge the forge refused as not mergeable (MG-23): below merge.conflict_runs the task is queued
// for a fresh run that merges the base in and pushes; after them the owner is asked with ownerDetail.
func (s *Scheduler) conflictRun(ctx context.Context, j mergeJob, ownerDetail string) error {
	if err := s.endGo(ctx, j.p, j.run, "", "the base conflicts with the branch"); err != nil {
		return err
	}
	evs, err := s.d.Store.Events(ctx, j.run.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the events of %s: %w", j.run.TaskID, err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == model.EventTaskResumed && strings.HasPrefix(ev.Detail, ConflictRunDetail) {
			n++
		}
	}
	limit := j.p.Merge.ConflictRuns
	if n >= limit {
		return s.giveUpMerge(ctx, j.p, j.run, model.StopTransient, owner.MergeConflictMarker+ownerDetail)
	}
	detail := fmt.Sprintf("%s%s no longer merges cleanly (run %d of %d): merge the base into the branch, resolve the "+
		"conflicts, run the CI mirror and push; forge: %s", ConflictRunDetail, j.ref(), n+1, limit, ownerDetail)
	timers, err := s.taskTimers(ctx, j.run.TaskID)
	if err != nil {
		return err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		// A merge runs on a gating task; it goes through running to queued.
		if err := tx.SetTaskState(ctx, j.run.TaskID, model.TaskRunning, detail); err != nil {
			return err
		}
		if err := endRun(ctx, tx, j.run.ID, detail); err != nil {
			return err
		}
		if err := tx.SetTaskState(ctx, j.run.TaskID, model.TaskQueued, detail); err != nil {
			return err
		}
		if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: j.p.Name,
			TaskID: j.run.TaskID, RunID: j.run.ID, Detail: detail}); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return fmt.Errorf("sched: queue %s for a conflict run: %w", j.run.TaskID, err)
	}
	s.logFor(j.p.Name, j.run.TaskID, j.run.ID).WarnContext(ctx, "sched: "+detail)
	return nil
}
