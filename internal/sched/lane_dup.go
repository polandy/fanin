package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
	"github.com/polandy/fanin/internal/store"
)

// The details of a duplicate's end and of the note to the open task's worker (SCENARIOS CH-39).
const (
	// DupMergedDetail is the cancel reason of a duplicate whose open task merged; the task id follows.
	DupMergedDetail = "superseded: the fix task it duplicates merged: "
	// DupNoteHeader leads the note a live worker gets for a duplicate of its task.
	DupNoteHeader = "fanin: another fix task names the same cause as yours and waits behind you. Its text:\n\n"
)

// noteDuplicate tells the live worker of the open task what the new duplicate asked for.
func (s *Scheduler) noteDuplicate(ctx context.Context, p config.Project, ev model.Event) error {
	dup, err := s.d.Store.Task(ctx, ev.TaskID)
	if err != nil {
		return fmt.Errorf("sched: read the duplicate %s: %w", ev.TaskID, err)
	}
	if dup.DuplicateOf == "" {
		return nil
	}
	runs, err := s.d.Store.Runs(ctx, dup.DuplicateOf)
	if err != nil {
		return fmt.Errorf("sched: read the runs of %s: %w", dup.DuplicateOf, err)
	}
	n := len(runs)
	if n == 0 || (runs[n-1].State != model.RunWorking && runs[n-1].State != model.RunStalled) {
		return nil
	}
	if err := promptSubmitted(ctx, s.d.Runtime, s.logFor(p.Name, dup.DuplicateOf, runs[n-1].ID), handle(p.Name, runs[n-1]),
		DupNoteHeader+dup.Prompt); err != nil {
		s.logFor(p.Name, dup.DuplicateOf, runs[n-1].ID).WarnContext(ctx, "sched: cannot note the duplicate fix task to the worker",
			"duplicate", dup.ID, "err", err)
	}
	return nil
}

// settleDuplicates ends or starts the duplicates of lane task id: merged cancels them as superseded, a failed or
// canceled id lets the oldest live one enter the lane and the rest wait behind it (SCENARIOS CH-39).
func (s *Scheduler) settleDuplicates(ctx context.Context, p config.Project, id model.TaskID, merged bool) error {
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		dups, err := tx.Duplicates(ctx, id)
		if err != nil {
			return err
		}
		var live []model.Task
		for _, d := range dups {
			if !d.State.Terminal() {
				live = append(live, d)
			}
		}
		if merged {
			for _, d := range live {
				detail := DupMergedDetail + string(id)
				if err := tx.SetTaskState(ctx, d.ID, model.TaskCanceled, detail); err != nil {
					return err
				}
				if _, err := tx.AppendEvent(ctx, model.Event{Type: model.EventTaskCancelled, Project: p.Name,
					TaskID: d.ID, Detail: detail}); err != nil {
					return err
				}
				if err := owner.SupersedeTx(ctx, tx, d.ID, id, detail); err != nil {
					return err
				}
			}
			return nil
		}
		if len(live) == 0 {
			return nil
		}
		next := live[0]
		cause, ok, err := tx.FixCause(ctx, next.ID)
		if err != nil {
			return err
		}
		if !ok {
			cause = model.CauseOfText("", next.Title+"\n"+next.Prompt)
		}
		if _, _, err := tx.EnterFixLane(ctx, next.ID, next.Prompt != "", cause, true); err != nil {
			return err
		}
		return tx.RepointDuplicates(ctx, id, next.ID)
	})
	if err != nil {
		return fmt.Errorf("sched: settle the duplicates of fix task %s: %w", id, err)
	}
	return nil
}

// laneCancelled runs the cancel follow-up of a task, settles its duplicates, then its fix-task follow-up.
func (s *Scheduler) laneCancelled(ctx context.Context, p config.Project, id model.TaskID) error {
	if err := s.salvageCancelled(ctx, p, id); err != nil {
		return err
	}
	if err := s.cancelled(ctx, p, id); err != nil {
		return err
	}
	if err := s.settleDuplicates(ctx, p, id, false); err != nil {
		return err
	}
	s.clashResumeScan(ctx, p)
	return s.fixCancelled(ctx, p, id)
}

// laneMerged cancels the duplicates of a merged task, lifts the release hold of its PR, then resumes the tasks
// waiting on its fix.
func (s *Scheduler) laneMerged(ctx context.Context, p config.Project, ev model.Event) error {
	if err := s.settleDuplicates(ctx, p, ev.TaskID, true); err != nil {
		return err
	}
	if err := s.releaseMerged(ctx, p, ev.TaskID); err != nil {
		return err
	}
	s.clashResumeScan(ctx, p)
	return s.resumeFixWaiters(ctx, ev.Project, ev.TaskID)
}

// laneFailed settles the duplicates of a task that moved to failed; other moves leave them.
func (s *Scheduler) laneFailed(ctx context.Context, p config.Project, ev model.Event) error {
	if ev.To != model.TaskFailed {
		return nil
	}
	s.clashResumeScan(ctx, p)
	return s.settleDuplicates(ctx, p, ev.TaskID, false)
}
