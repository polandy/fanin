package sched

import (
	"context"
	"fmt"
	"strconv"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// carriedGate reports whether the gate of run's gating task started while run was still at work, so run may push heads
// nobody checked the scope of. It compares the events, so it holds after run's done_pr and a restart (SCENARIOS GH-105).
func (s *Scheduler) carriedGate(ctx context.Context, run model.Run) (bool, error) {
	cur, err := s.d.Store.Run(ctx, run.ID)
	if err != nil {
		return false, fmt.Errorf("sched: read run %s: %w", run.ID, err)
	}
	if atWork(cur) || cur.State != model.RunReported {
		return atWork(cur), nil
	}
	states, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventRunState)
	if err != nil {
		return false, fmt.Errorf("sched: read when run %s reported: %w", run.ID, err)
	}
	starts, err := s.d.Store.TaskEventsOfType(ctx, run.TaskID, model.EventGateStarted)
	if err != nil {
		return false, fmt.Errorf("sched: read the gate starts of %s: %w", run.TaskID, err)
	}
	var reported, started int64
	for _, ev := range states {
		if ev.RunID == run.ID && ev.Attrs[model.AttrRunState] == string(model.RunReported) {
			reported = ev.Seq
		}
	}
	if len(starts) > 0 {
		started = starts[len(starts)-1].Seq
	}
	return started < reported, nil
}

// gatingHead takes a new head of gating run's PR: it is gated at once, or on a carried gate the task goes back to
// running, where the caller sends the head through hygiene and scope first; taken is false then (SCENARIOS GH-105).
func (s *Scheduler) gatingHead(ctx context.Context, p config.Project, run model.Run, pr int,
	head forge.PR) (taken bool, err error) {
	id := run.TaskID
	if _, held := s.held[id]; held || s.busy[id] != turnIdle || s.inFlight(id, model.LeaseMerge) {
		return true, nil
	}
	carried, err := s.carriedGate(ctx, run)
	if err != nil {
		return true, err
	}
	if !carried {
		return true, s.regateHead(ctx, p, run, pr, head)
	}
	if s.catchingUpOn(id) {
		return true, nil // the head may be a base merge fanind is still making; a later read takes it
	}
	return false, s.leaveGate(ctx, p, run, head.HeadSHA)
}

// leaveGate ends the gate wait of run's task and moves the task back to running for the new head sha.
func (s *Scheduler) leaveGate(ctx context.Context, p config.Project, run model.Run, sha string) error {
	waits, err := s.gateWaits(ctx, run.TaskID)
	if err != nil {
		return err
	}
	if err := s.endReviews(ctx, p, run.TaskID, sha); err != nil {
		return err
	}
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		if err := disarm(ctx, tx, waits); err != nil {
			return err
		}
		return tx.SetTaskState(ctx, run.TaskID, model.TaskRunning, HeadDetail)
	})
	if err != nil {
		return fmt.Errorf("sched: take task %s back for its new head: %w", run.TaskID, err)
	}
	delete(s.gates, run.TaskID)
	return nil
}

// gateWaits is the armed gate timers of task id.
func (s *Scheduler) gateWaits(ctx context.Context, id model.TaskID) ([]store.Timer, error) {
	timers, err := s.taskTimers(ctx, id)
	if err != nil {
		return nil, err
	}
	var waits []store.Timer
	for _, t := range timers {
		if gateTimer(t.Kind) {
			waits = append(waits, t)
		}
	}
	return waits, nil
}

// uncheckedHead drops the final gate answer res for a head that a carried gate did not start on and reads the PR for
// headSeen; the gate timer reads the gate again should that head be gone (SCENARIOS GH-105).
func (s *Scheduler) uncheckedHead(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (bool, error) {
	gated := s.heads.gated[run.TaskID]
	if gated == "" || res.Head == "" || res.Head == gated || res.Cause == gate.CauseClosed {
		return false, nil
	}
	carried, err := s.carriedGate(ctx, run)
	if err != nil || !carried {
		return false, err
	}
	if err := s.armRegate(ctx, p, run.TaskID, s.d.Clock.Now().Add(gate.RetryInterval)); err != nil {
		return false, err
	}
	s.readHead(ctx, p, run.TaskID, run, pr)
	return true, nil
}

// checkedHead is the only head a merge of run's carried gate may bind to, "" for any other gate.
func (s *Scheduler) checkedHead(ctx context.Context, run model.Run) (string, error) {
	carried, err := s.carriedGate(ctx, run)
	if err != nil || !carried {
		return "", err
	}
	return s.heads.gated[run.TaskID], nil
}

// gateScopeRed reads the head of PR pr in the background and gates it with fanin/scope red, so the worker gets
// the red check. Any other head than asked, the one the owner left as is, has its own scope checked first (SCENARIOS SC-6).
func (s *Scheduler) gateScopeRed(ctx context.Context, p config.Project, run model.Run, pr int, asked string) error {
	if s.d.Gates == nil {
		return s.startGate(ctx, p, run, pr, nil)
	}
	ref := "#" + strconv.Itoa(pr)
	r, target, err := s.d.Gates.For(ctx, p, pr)
	if err != nil {
		return s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
	}
	log := s.logFor(p.Name, run.TaskID, run.ID)
	s.headStep(ctx, log, p, run.TaskID, func(ctx context.Context) {
		head, err := r.PR(ctx, target.Repo, target.Number)
		s.post(ctx, func(ctx context.Context) {
			if ctx.Err() != nil || s.gone(ctx, run.TaskID) {
				return
			}
			switch {
			case err == nil && (asked == "" || head.HeadSHA != asked):
				err = s.headTurn(ctx, p, run, pr, head)
			case err == nil:
				err = s.startGate(ctx, p, run, pr, withScope(head, forge.StatusFailure, s.d.Clock.Now()))
			default:
				err = s.askOwnerErr(ctx, p, run, model.StopGate, err, GateErrorDetail+ref+": "+err.Error())
			}
			if err != nil {
				s.fail(ctx, fmt.Errorf("sched: gate %s of %s with the scope left as is: %w", ref, run.TaskID, err))
			}
		})
	})
	return nil
}
