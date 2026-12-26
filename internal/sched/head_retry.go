package sched

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// headUnreadable reads the head again after a doubling gate.RetryInterval while the error is transient, at most
// gate.MaxReadErrors reads in all; a permanent error or the last failed read asks the owner (SCENARIOS GH-28).
func (s *GateControl) headUnreadable(ctx context.Context, p config.Project, run model.Run, ref string, err error) error {
	if deferred, derr := s.host.deferForge(ctx, p, run, ref, err); deferred {
		return derr
	}
	if forge.Transient(err) || errors.Is(err, errHeadBehind) {
		if again, armErr := s.headAgain(ctx, p, run, ref, err); again || armErr != nil {
			return armErr
		}
	}
	delete(s.headReads, run.TaskID)
	return s.host.askOwnerErr(ctx, p, run, model.StopGate, err, fmt.Sprintf("%s%s: head unreadable: %v", GateErrorDetail, ref, err))
}

// headAgain counts a failed try at run's head and arms the head retry after a doubling gate.RetryInterval; it reports
// false once gate.MaxReadErrors tries failed.
func (s *GateControl) headAgain(ctx context.Context, p config.Project, run model.Run, ref string, cause error) (bool, error) {
	s.headReads[run.TaskID]++
	n := s.headReads[run.TaskID]
	if n >= gate.MaxReadErrors {
		return false, nil
	}
	due := s.d.Clock.Now().Add(gate.RetryInterval << (n - 1))
	s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: head check failed, trying again", "pr", ref,
		"tries", n, "err", cause)
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerHeadRetry, DueAt: due})
		return err
	})
	return err == nil, err
}

// fireHeadRetry reads the head of a reported PR, or of one a working run carries, again; a task or run that moved on
// only loses the timer.
func (s *GateControl) fireHeadRetry(ctx context.Context, p config.Project, t store.Timer, task model.Task,
	runs []model.Run) error {
	if err := s.host.rearm(ctx, t, time.Time{}, nil); err != nil {
		return err
	}
	if task.State != model.TaskRunning || len(runs) == 0 {
		delete(s.headReads, t.TaskID)
		delete(s.host.hygieneOutages(), t.TaskID)
		return nil
	}
	run := runs[len(runs)-1]
	if run.State == model.RunReported && !holdsPR(run) {
		cur, pr, ok, err := s.retriedPR(ctx, task, runs)
		if err != nil {
			return err
		}
		if ok {
			return s.checkHead(ctx, p, cur, pr)
		}
	}
	if s.host.retryCarried(ctx, p, task, runs) {
		return nil
	}
	if took, err := s.weighDeferred(ctx, p, task, run); took || err != nil {
		return err
	}
	if run.State != model.RunReported || !holdsPR(run) {
		delete(s.headReads, t.TaskID)
		delete(s.host.hygieneOutages(), t.TaskID)
		return nil
	}
	if took, err := s.host.gateLeftScope(ctx, p, run); took || err != nil {
		return err
	}
	return s.checkHead(ctx, p, run, run.Result.PR)
}

// filesUnreadable re-gates after a doubling gate.RetryInterval while the changed-files read fails transiently, at
// most gate.MaxReadErrors reads in all; a permanent error or the last failed read asks the owner (SCENARIOS GH-29).
func (s *GateControl) filesUnreadable(ctx context.Context, p config.Project, run model.Run, ref string, err error) error {
	if deferred, derr := s.host.deferForge(ctx, p, run, ref, err); deferred {
		return derr
	}
	s.filesReads[run.TaskID]++
	if forge.Transient(err) && s.filesReads[run.TaskID] < gate.MaxReadErrors {
		due := s.d.Clock.Now().Add(gate.RetryInterval << (s.filesReads[run.TaskID] - 1))
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: changed files read failed, gating again",
			"pr", ref, "reads", s.filesReads[run.TaskID], "err", err)
		return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: gate.TimerRetry, DueAt: due})
			return err
		})
	}
	delete(s.filesReads, run.TaskID)
	return s.host.askOwnerErr(ctx, p, run, model.StopGate, err, FilesUnreadDetail+ref+": "+err.Error())
}
