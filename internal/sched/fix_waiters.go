package sched

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// resumeFixWaiters moves on, once, each task paused on a suspect test or a base check that task fix fixes, and
// forgets the waits: a PR whose live worker holds its reported result is gated again, any other waiter is queued
// again; a waiter the owner already moved on is only forgotten. It runs when fix merges and when its ci hold is
// lifted (SCENARIOS BR-6, GH-50).
func (s *Timers) resumeFixWaiters(ctx context.Context, project string, fix model.TaskID) error {
	if fix == "" {
		return nil
	}
	var out []movedWaiter
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		out = nil
		tests, err := tx.FixedSuspects(ctx, project, fix)
		if err != nil {
			return err
		}
		for _, test := range tests {
			moved, err := s.resumeTestWaiters(ctx, tx, project, fix, test)
			if err != nil {
				return err
			}
			out = append(out, moved...)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("sched: resume the tasks waiting on the fix %s: %w", fix, err)
	}
	for _, m := range out {
		s.logFor(project, m.id, "").InfoContext(ctx, "sched: task resumed, what it waited on is fixed",
			"fix_task", fix, "gated_again", m.regate)
	}
	return nil
}

// movedWaiter is a waiter a fix moved on; regate says it is gated again rather than queued.
type movedWaiter struct {
	id     model.TaskID
	regate bool
}

// resumeTestWaiters forgets the waits on the fixed test in tx and moves each paused waiter on.
func (s *Timers) resumeTestWaiters(ctx context.Context, tx *store.Tx, project string, fix model.TaskID,
	test string) ([]movedWaiter, error) {
	waiters, err := tx.SuspectWaiters(ctx, project, test)
	if err != nil {
		return nil, err
	}
	var out []movedWaiter
	for _, id := range waiters {
		if err := tx.DropSuspectWait(ctx, test, id); err != nil {
			return nil, err
		}
		task, err := tx.TaskRef(ctx, id)
		if err != nil {
			return nil, err
		}
		if task.State != model.TaskPaused {
			continue
		}
		regate, err := s.resumeWaiter(ctx, tx, project, fix, test, id)
		if err != nil {
			return nil, err
		}
		out = append(out, movedWaiter{id: id, regate: regate})
	}
	return out, nil
}

// resumeWaiter moves paused waiter id on in tx: back to running with gate_retried when its latest run reported a PR
// and its worker still runs, else to queued with task_resumed, ending a run that has not ended; regate says which.
func (s *Timers) resumeWaiter(ctx context.Context, tx *store.Tx, project string, fix model.TaskID, test string,
	id model.TaskID) (bool, error) {
	last, err := tx.LatestRun(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	hasRun := err == nil
	if hasRun && last.State == model.RunReported && last.Result != nil && last.Result.Kind == model.ResultDonePR &&
		s.host.watchOf(last.ID) != nil && !s.host.paneGone(last.ID) {
		if err := tx.SetTaskState(ctx, id, model.TaskRunning, HoldRegateDetail); err != nil {
			return false, err
		}
		_, err := tx.AppendEvent(ctx, model.Event{Type: model.EventGateRetried, Project: project, TaskID: id,
			RunID: last.ID, Detail: HoldRegateDetail})
		return true, err
	}
	detail := fmt.Sprintf(FixMergedDetail, fix, test)
	if strings.HasPrefix(test, HoldCheckKey) {
		detail = HoldRequeueDetail
	}
	resumed := model.Event{Type: model.EventTaskResumed, Project: project, TaskID: id, Detail: detail}
	if hasRun && !last.State.Terminal() {
		if err := endRun(ctx, tx, last.ID, detail); err != nil {
			return false, err
		}
		resumed.RunID = last.ID
	}
	if err := tx.SetTaskState(ctx, id, model.TaskQueued, detail); err != nil {
		return false, err
	}
	_, err = tx.AppendEvent(ctx, resumed)
	return false, err
}
