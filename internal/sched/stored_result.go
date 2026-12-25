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

// RecoveredDetail leads the detail of a blocked task whose live run holds a stored result and goes to the gate on
// start (SCENARIOS AW-57).
const RecoveredDetail = "result stored, gated: "

// takeStored hands the stored done_pr of a live run that no result event delivered (a fix round's repeated done_pr
// is unchanged, WD-18) to the loop as a report would (SCENARIOS AW-57); a stop before the answer to that report was sent
// is none (SCENARIOS GH-109). It reports whether the stop is dealt with.
func (s *Scheduler) takeStored(ctx context.Context, p config.Project, run model.Run) (bool, error) {
	if run.Result == nil || run.Result.Kind != model.ResultDonePR ||
		(run.State != model.RunWorking && run.State != model.RunStalled) {
		return false, nil
	}
	if w := s.watchOf(run.ID); w != nil && w.unanswered.Load() {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: worker stopped before the answer to its report was sent")
		return true, nil
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: stopped worker holds a stored result, gating it",
		"kind", string(run.Result.Kind))
	err := s.onStoreEvent(ctx, model.Event{Type: model.EventResultReported, Project: p.Name, TaskID: run.TaskID,
		RunID: run.ID})
	return true, err
}

// reportAgain appends result_reported again for a run whose worker reported before its start was recorded: the loop
// read that event while the run was starting and could not move it. Call it in the transaction that records the start,
// so the event's retry and a restart keep the result; an event after cursor is still to be read (SCENARIOS SP-38).
func reportAgain(ctx context.Context, tx *store.Tx, project string, run model.Run, cursor int64) error {
	if run.Result == nil {
		return nil
	}
	ev, err := tx.LastTaskEvent(ctx, run.TaskID, model.EventResultReported)
	if err != nil {
		return fmt.Errorf("sched: read the early result of run %s: %w", run.ID, err)
	}
	if ev.RunID == run.ID && ev.Seq > cursor {
		return nil
	}
	_, err = tx.AppendEvent(ctx, model.Event{Type: model.EventResultReported, Project: project, TaskID: run.TaskID,
		RunID: run.ID, Detail: string(run.Result.Kind)})
	return err
}

// resumeBlocked moves a needs_owner task that was blocked as "no status" back to running and takes the stored
// result of its live latest run, so a worker whose report was missed is gated without a new run (SCENARIOS AW-57);
// one whose tail shows the usage limit is held until the reset instead (GH-70).
func (s *Scheduler) resumeBlocked(ctx context.Context, p config.Project, t model.Task) error {
	runs, err := s.d.Store.Runs(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the runs: %w", err)
	}
	if len(runs) == 0 {
		return nil
	}
	run := runs[len(runs)-1]
	evs, err := s.d.Store.Events(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("read the events: %w", err)
	}
	detail := ""
	for _, ev := range evs {
		if ev.Type == model.EventTaskState {
			detail = ev.Detail
		}
	}
	if run.Result == nil || run.Result.Kind != model.ResultDonePR || run.Result.PR <= 0 ||
		(run.State != model.RunWorking && run.State != model.RunStalled) {
		_, err := s.resumeQuotaBlocked(ctx, p, t, run, detail)
		return err
	}
	if !strings.HasPrefix(detail, BlockedDetail) || !strings.Contains(detail, ": "+NoStatus+";") {
		return nil
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		return tx.SetTaskState(ctx, t.ID, model.TaskRunning, RecoveredDetail+"#"+strconv.Itoa(run.Result.PR))
	})
	if err != nil {
		return fmt.Errorf("move the task to running: %w", err)
	}
	if s.d.Owner != nil {
		s.closeStale(ctx, t)
	}
	_, err = s.takeStored(ctx, p, run)
	return err
}
