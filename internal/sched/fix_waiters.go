package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// resumeFixWaiters queues again each task paused on a suspect test that the merged task fixed, once, and forgets
// the waits; a waiter the owner already moved on is only forgotten (SCENARIOS BR-6).
func (s *Scheduler) resumeFixWaiters(ctx context.Context, ev model.Event) error {
	var resumed []model.TaskID
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		resumed = nil
		tests, err := tx.FixedSuspects(ctx, ev.Project, ev.TaskID)
		if err != nil {
			return err
		}
		for _, test := range tests {
			waiters, err := tx.SuspectWaiters(ctx, ev.Project, test)
			if err != nil {
				return err
			}
			for _, id := range waiters {
				if err := tx.DropSuspectWait(ctx, test, id); err != nil {
					return err
				}
				task, err := tx.Task(ctx, id)
				if err != nil {
					return err
				}
				if task.State != model.TaskPaused {
					continue
				}
				detail := fmt.Sprintf(FixMergedDetail, ev.TaskID, test)
				if err := tx.SetTaskState(ctx, id, model.TaskQueued, detail); err != nil {
					return err
				}
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskResumed, Project: ev.Project,
					TaskID: id, Detail: detail}); err != nil {
					return err
				}
				resumed = append(resumed, id)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: resume the tasks waiting on the fix %s: %w", ev.TaskID, err)
	}
	for _, id := range resumed {
		s.logFor(ev.Project, id, "").InfoContext(ctx, "sched: task resumed, its suspect test is fixed", "fix_task", ev.TaskID)
	}
	return nil
}
