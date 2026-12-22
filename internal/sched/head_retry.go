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
	if deferred, derr := s.host.deferRateLimit(ctx, p, run, ref, err); deferred {
		return derr
	}
	s.headReads[run.TaskID]++
	if (forge.Transient(err) || errors.Is(err, errHeadBehind)) && s.headReads[run.TaskID] < gate.MaxReadErrors {
		due := s.d.Clock.Now().Add(gate.RetryInterval << (s.headReads[run.TaskID] - 1))
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx, "sched: head read failed, reading again", "pr", ref,
			"reads", s.headReads[run.TaskID], "err", err)
		return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
			_, err := tx.ArmTimer(ctx, store.Timer{Project: p.Name, TaskID: run.TaskID, Kind: TimerHeadRetry, DueAt: due})
			return err
		})
	}
	delete(s.headReads, run.TaskID)
	return s.host.askOwnerErr(ctx, p, run, model.StopGate, err, fmt.Sprintf("%s%s: head unreadable: %v", GateErrorDetail, ref, err))
}

// fireHeadRetry reads the head of a reported PR again; a task or run that moved on only loses the timer.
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
	if run.State != model.RunReported || run.Result == nil || run.Result.Kind != model.ResultDonePR {
		delete(s.headReads, t.TaskID)
		delete(s.host.hygieneOutages(), t.TaskID)
		return nil
	}
	return s.checkHead(ctx, p, run, run.Result.PR)
}

// filesUnreadable re-gates after a doubling gate.RetryInterval while the changed-files read fails transiently, at
// most gate.MaxReadErrors reads in all; a permanent error or the last failed read asks the owner (SCENARIOS GH-29).
func (s *GateControl) filesUnreadable(ctx context.Context, p config.Project, run model.Run, ref string, err error) error {
	if deferred, derr := s.host.deferRateLimit(ctx, p, run, ref, err); deferred {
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
