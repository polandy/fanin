package sched

import (
	"context"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/store"
)

// taskFirer is the handler of a gate or head retry timer, which fire on the task whatever its runs; nil for a run
// timer.
func (s *Timers) taskFirer(kind string) func(context.Context, config.Project, store.Timer, model.Task, []model.Run) error {
	switch {
	case gateTimer(kind):
		return s.host.fireGate
	case kind == TimerHeadRetry:
		return s.host.fireHeadRetry
	}
	return nil
}

// runEnded says the task or its latest run has ended or reported: its run timers are only disarmed.
func runEnded(task model.Task, runs []model.Run) bool {
	return len(runs) == 0 || task.State.Terminal() || runs[len(runs)-1].State.Terminal() ||
		runs[len(runs)-1].State == model.RunReported
}

// quotaHolds holds the run while the model's usage limit stands, but for a footer wait; held is true when the
// quota holds the timer itself (SCENARIOS GH-65 to GH-67).
func (s *Timers) quotaHolds(ctx context.Context, p config.Project, t store.Timer, run model.Run) (bool, error) {
	if until, active := s.host.quotaUntil(); active && t.Kind != TimerAwait {
		if err := s.host.holdRun(ctx, p, run, "", until); err != nil {
			return true, err
		}
	}
	return s.host.quotaHeldTimer(ctx, p, t, run)
}

// fireAwait looks again at a worker that stopped while its background footer was live (SCENARIOS AW-11).
func (s *Timers) fireAwait(ctx context.Context, p config.Project, t store.Timer, run model.Run) error {
	w := s.host.watchOf(run.ID)
	if w != nil && !w.seen {
		// The status is not read yet after a restart: the wait looks again later (RP-2).
		return s.rearm(ctx, t, s.d.Clock.Now().Add(FooterWait(p)), nil)
	}
	if err := s.rearm(ctx, t, time.Time{}, nil); err != nil {
		return err
	}
	if w != nil && w.last.Type == runtime.RunEventIdle {
		return s.silentStop(ctx, p, w, w.last)
	}
	return nil
}

// spareRecent spares the stall of a run with recent activity until due; background work held is recorded.
func (s *Timers) spareRecent(ctx context.Context, p config.Project, t store.Timer, run model.Run, due,
	now time.Time) error {
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: stall spared: recent activity",
		"agent", run.Worker.Agent)
	if w := s.host.watchOf(run.ID); w != nil && w.heldInBackground(now) {
		return s.rearm(ctx, t, due, sparedProgress(p.Name, run, model.ProgressStallSparedBG))
	}
	return s.rearm(ctx, t, due, nil)
}

// stallUnlessOwner stalls a run without a heartbeat since act, unless it waits on the owner.
func (s *Timers) stallUnlessOwner(ctx context.Context, p config.Project, run model.Run, act, now time.Time) error {
	waits, err := s.host.waitsOnOwner(ctx, run, act)
	if err != nil {
		return err
	}
	if waits {
		s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: stall spared: waits on the owner",
			"agent", run.Worker.Agent)
		return nil
	}
	detail := fmt.Sprintf("%sno heartbeat for %s", StalledDetail, p.StallAfter.Std())
	if w := s.host.watchOf(run.ID); w != nil && w.heldInBackground(now) {
		detail += fmt.Sprintf("; background work held it, its pane output did not change for %s",
			now.Sub(act).Round(time.Second))
	}
	return s.stall(ctx, p, run.ID, detail, model.StallNoHeartbeat, "")
}
