package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// takeLatePR moves a needs_owner task back to running when its live latest run reports a PR after the task's last
// move, and closes the owner's stuck question; it reports whether the PR goes to the gate. Only a report newer
// than that move counts, so a replayed result never re-gates the move it caused (SCENARIOS OC-19, OA-51).
func (s *Scheduler) takeLatePR(ctx context.Context, p config.Project, task model.Task, run model.Run,
	ev model.Event) (bool, error) {
	if ev.Type != model.EventResultReported || run.Result.Kind != model.ResultDonePR || run.Result.PR <= 0 {
		return false, nil
	}
	evs, err := s.d.Store.Events(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of task %s: %w", task.ID, err)
	}
	var moved, reported int64
	for _, e := range evs {
		switch {
		case e.Type == model.EventTaskState:
			moved = e.Seq
		case e.Type == model.EventResultReported && e.RunID == run.ID:
			reported = e.Seq
		}
	}
	if reported <= moved {
		return false, nil
	}
	taken := false
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		taken = false
		latest, err := tx.LatestRun(ctx, task.ID)
		if err != nil || latest.ID != run.ID {
			return err
		}
		cur, err := tx.Task(ctx, task.ID)
		if err != nil || cur.State != model.TaskNeedsOwner {
			return err
		}
		taken = true
		return tx.SetTaskState(ctx, task.ID, model.TaskRunning, LatePRDetail+"#"+strconv.Itoa(run.Result.PR))
	})
	if err != nil {
		return false, fmt.Errorf("sched: take the PR of task %s: %w", task.ID, err)
	}
	if !taken {
		return false, nil
	}
	if s.d.Owner != nil {
		s.closeStale(ctx, task)
	}
	s.logFor(p.Name, task.ID, run.ID).InfoContext(ctx, "sched: a PR reported after the owner question goes to the gate",
		"pr", run.Result.PR)
	return true, nil
}
