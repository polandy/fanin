package sched

import (
	"context"
	"errors"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// timedStep runs one loop step and observes its duration (SCENARIOS OB-34).
func (s *Scheduler) timedStep(ctx context.Context) {
	began := s.d.Clock.Now()
	s.step(ctx)
	s.d.Timings.LoopStep(s.d.Clock.Now().Sub(began))
}

// observeCIWait observes the time from the task's last gate start to the final read of its gate (SCENARIOS OB-31).
func (s *Scheduler) observeCIWait(ctx context.Context, p string, run model.Run) {
	ev, err := s.d.Store.LastTaskEvent(ctx, run.TaskID, model.EventGateStarted)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		s.logFor(p, run.TaskID, run.ID).WarnContext(ctx, "sched: gate start unreadable; CI wait not observed",
			"err", err)
	default:
		s.d.Timings.CIWait(s.d.Clock.Now().Sub(ev.At))
	}
}

// observeMerge observes the time from the task's creation to its merge and the fix rounds of its runs
// (SCENARIOS OB-32).
func (s *Scheduler) observeMerge(ctx context.Context, p string, run model.Run) {
	task, err := s.d.Store.Task(ctx, run.TaskID)
	var runs []model.Run
	if err == nil {
		runs, err = s.d.Store.Runs(ctx, run.TaskID)
	}
	if err != nil {
		s.logFor(p, run.TaskID, run.ID).WarnContext(ctx, "sched: merged task unreadable; merge not observed",
			"err", err)
		return
	}
	rounds := 0
	for _, r := range runs {
		rounds += r.Budget.FixRounds
	}
	s.d.Timings.Merged(s.d.Clock.Now().Sub(task.CreatedAt), rounds)
}

// sampleRows samples the store's row counts off the loop, one sample at a time; a failed count keeps the last ones and
// counts an error (SCENARIOS OB-36). None starts while a retention pass is due: its reader would block the WAL
// checkpoint of that pass, which does not wait (SCENARIOS SQ-32).
func (s *Scheduler) sampleRows(ctx context.Context) {
	if !s.d.Clock.Now().Before(s.retentionAt) || !s.sampling.CompareAndSwap(false, true) {
		return
	}
	s.goCounted(ctx, s.d.Log, func(ctx context.Context) {
		defer s.sampling.Store(false)
		rows, err := s.d.Store.RowCounts(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.d.Log.WarnContext(ctx, "sched: store row counts unreadable; keeping the last ones", "err", err)
		}
		s.d.Timings.SampleRows(rows, err)
	})
}
