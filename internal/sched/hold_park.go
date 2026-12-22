package sched

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/gate"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// The park of a PR whose only red is the red base a ci hold stands on (SCENARIOS GH-49, GH-50).
const (
	// HoldCheckKey leads the suspect key of a base check a ci hold names, to tell it from a test.
	HoldCheckKey = model.HoldCheckKey
	// HoldParkedDetail is the task detail of a PR parked on ci hold %s until fix %s merges, red only on checks %s.
	HoldParkedDetail = "parked on ci hold %s " + model.HoldParkedFix + " or the base is green: red only on %s"
	// HoldRegateDetail is the task detail of a hold-parked PR whose worker is gated again once the hold is gone.
	HoldRegateDetail = "the ci hold is gone: the PR is gated again after a catch-up of the base"
	// HoldRequeueDetail is the detail of a hold-parked task queued again once the hold is gone, its worker gone.
	HoldRequeueDetail = "the ci hold is gone and its worker too: queued again"
)

// parkOnHold parks the task of run on the fix of the project's ci hold when every red check of res is one the hold
// names; parked is false when the PR is red on its own: another check or cause, or a test the hold's cause does not
// name (SCENARIOS GH-49).
func (s *Scheduler) parkOnHold(ctx context.Context, p config.Project, run model.Run, pr int,
	res gate.Result) (bool, error) {
	if res.Cause != gate.CauseCI || len(res.Also) > 0 || len(res.Failed) == 0 {
		return false, nil
	}
	h, ok, err := s.activeCIHold(ctx, p.Name, "")
	if err != nil {
		return false, fmt.Errorf("sched: %w", err)
	}
	if !ok || h.FixTask == "" || h.FixTask == run.TaskID || !containsAll(holdChecks(p, h), res.Failed) {
		return false, nil
	}
	own, err := s.namesOwnTest(ctx, p, run, pr, h)
	if err != nil || own {
		return false, err
	}
	return true, s.holdPark(ctx, p, run, h, res.Failed)
}

// holdChecks are the base checks ci hold h names in its reason; a reason set by hand names none.
func holdChecks(p config.Project, h model.Hold) []string {
	rest, ok := strings.CutPrefix(h.Reason, CIFixTitle+p.Base+": ")
	if !ok {
		rest, ok = strings.CutPrefix(h.Reason, model.SharedRedPrefix)
	}
	if !ok || rest == "" {
		return nil
	}
	return strings.Split(rest, ", ")
}

// namesOwnTest reports whether the failed log of PR pr names a test the cause of hold h does not, when both name
// tests; an unreadable log names none.
func (s *Scheduler) namesOwnTest(ctx context.Context, p config.Project, run model.Run, pr int,
	h model.Hold) (bool, error) {
	if s.d.FailLog == nil {
		return false, nil
	}
	var held []string
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		keys, err := tx.FixedSuspects(ctx, p.Name, h.FixTask)
		held = slices.DeleteFunc(keys, func(k string) bool { return strings.HasPrefix(k, HoldCheckKey) })
		return err
	})
	if err != nil {
		return false, fmt.Errorf("sched: read the tests of ci hold %s: %w", h.ID, err)
	}
	if len(held) == 0 {
		return false, nil
	}
	raw, err := s.d.FailLog.FailedLog(ctx, p, pr)
	if err != nil {
		s.logFor(p.Name, run.TaskID, run.ID).WarnContext(ctx,
			"sched: failed step log unreadable; the PR counts as red only on the base", "pr", pr, "err", err)
		return false, nil
	}
	return slices.ContainsFunc(digest.Parse(raw).Tests(), func(t string) bool {
		return !slices.Contains(held, model.SuspectKey(t))
	}), nil
}

// holdPark pauses the task of run on a suspect wait for each red check, fixed by the hold's fix task, and keeps the
// reported run and its worker for the gate after the lift; it spends no budget and asks no one.
func (s *Scheduler) holdPark(ctx context.Context, p config.Project, run model.Run, h model.Hold, checks []string) error {
	timers, err := s.taskTimers(ctx, run.TaskID)
	if err != nil {
		return err
	}
	detail := fmt.Sprintf(HoldParkedDetail, h.ID, h.FixTask, strings.Join(checks, ", "))
	err = s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		for _, c := range checks {
			key := HoldCheckKey + c
			rows, err := tx.SuspectTests(ctx, p.Name, key)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(rows, func(r model.SuspectTest) bool {
				return r.TaskID == run.TaskID && r.FixTask == h.FixTask
			}) {
				if err := tx.AddSuspectTest(ctx, model.SuspectTest{Project: p.Name, Test: key, TaskID: run.TaskID,
					RunID: run.ID, FixTask: h.FixTask}); err != nil {
					return err
				}
			}
			if err := tx.AddSuspectWait(ctx, p.Name, key, run.TaskID); err != nil {
				return err
			}
		}
		if err := tx.SetTaskStateCause(ctx, run.TaskID, model.TaskPaused, model.StopOther, detail); err != nil {
			return err
		}
		return disarm(ctx, tx, timers)
	})
	if err != nil {
		return fmt.Errorf("sched: park task %s on ci hold %s: %w", run.TaskID, h.ID, err)
	}
	s.logFor(p.Name, run.TaskID, run.ID).InfoContext(ctx, "sched: "+detail)
	return nil
}
