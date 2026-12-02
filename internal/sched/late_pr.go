package sched

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// takeLatePR moves a needs_owner task back to running when its live latest run reports a PR after the ERROR, and
// closes the owner's stuck question; it reports whether the PR goes to the gate. Only a fresh report counts, and
// only when the task's last move to the owner was an ERROR (SCENARIOS OC-19).
func (s *Scheduler) takeLatePR(ctx context.Context, p config.Project, task model.Task, run model.Run,
	ev model.Event) (bool, error) {
	if ev.Type != model.EventResultReported || run.Result.Kind != model.ResultDonePR || run.Result.PR <= 0 {
		return false, nil
	}
	evs, err := s.d.Store.Events(ctx, task.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read the events of task %s: %w", task.ID, err)
	}
	var last string
	for _, e := range evs {
		if e.Type == model.EventTaskState {
			last = e.Detail
		}
	}
	if !strings.HasPrefix(last, GateErrorDetail) {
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
	s.logFor(p.Name, task.ID, run.ID).InfoContext(ctx, "sched: a PR reported after the ERROR goes to the gate",
		"pr", run.Result.PR)
	return true, nil
}
