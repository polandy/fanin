package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/digest"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// CIFixRenewedLog is logged when a ci hold gets a new fix task in place of the adopted one.
const CIFixRenewedLog = "sched: the adopted fix of a ci hold is gone or red; the hold has a new fix task"

// renewal is what renewCIFix did for a ci hold.
type renewal int

// The outcomes of a renewal: none leaves the hold as it is (its fix task is no adopted one, still at work, or the red
// head had its own fix task already), wait leaves it to a later read of the base, done ends the need for one.
const (
	renewNone renewal = iota
	renewWait
	renewDone
)

// renewCIFix gives base hold h a fix task of its own when it adopted its fix task and that one ended (ended says so
// ahead of the store) or its PR is red or closed, while the base is still red: one per red base head. It reads the
// forge, never call it on the loop; readErr is an unreadable PR or base (SCENARIOS MG-8).
func (s *Scheduler) renewCIFix(ctx context.Context, p config.Project, h model.Hold, ended bool) (out renewal, readErr,
	err error) {
	if s.d.BaseCI == nil || h.Scope == model.HoldScopeBranches {
		return renewNone, nil, nil
	}
	adopted, err := s.adoptedFix(ctx, h)
	if err != nil || !adopted {
		return renewNone, nil, err
	}
	if !ended {
		lost, readErr, err := s.fixLost(ctx, p, h.FixTask)
		if err != nil || readErr != nil || !lost {
			return renewNone, readErr, err
		}
	}
	head, readErr := s.d.BaseCI.BaseChecks(ctx, p)
	if readErr != nil {
		return renewWait, readErr, nil
	}
	verdict, red := baseVerdict(head.Checks)
	if verdict != ciRed || onlyHeadChecks(p, red) {
		return renewWait, nil, nil
	}
	d, err := s.baseFailLog(ctx, p, head.SHA)
	if errors.Is(err, forge.ErrRunPending) {
		return renewWait, nil, nil
	}
	if err != nil {
		return renewNone, nil, err
	}
	return s.replaceFix(ctx, p, h, head, red, d)
}

// adoptedFix reports whether h itself took its fix task from the open tasks: its adoption event is newer than the
// hold_set that last named the task, so a task the owner named is not adopted.
func (s *Scheduler) adoptedFix(ctx context.Context, h model.Hold) (bool, error) {
	newest := func(typ model.EventType) (int64, error) {
		evs, err := s.d.Store.TaskEventsOfType(ctx, h.FixTask, typ)
		if err != nil {
			return 0, fmt.Errorf("read the %s events of %s: %w", typ, h.FixTask, err)
		}
		var seq int64
		for _, ev := range evs {
			if ev.Attrs[model.AttrHoldID] == h.ID {
				seq = ev.Seq
			}
		}
		return seq, nil
	}
	took, err := newest(model.EventSuspectTest)
	if err != nil || took == 0 {
		return false, err
	}
	named, err := newest(model.EventHoldSet)
	return took > named, err
}

// fixLost reports whether fix task id ended or its PR is red or closed unmerged; readErr is an unreadable PR.
func (s *Scheduler) fixLost(ctx context.Context, p config.Project, id model.TaskID) (lost bool, readErr, err error) {
	fix, err := s.d.Store.Task(ctx, id)
	if err != nil {
		return false, nil, fmt.Errorf("read the fix task %s: %w", id, err)
	}
	if fix.State.Terminal() || fix.State == model.TaskFailed {
		return true, nil, nil
	}
	if s.d.CIFixes == nil {
		return false, nil, nil
	}
	pr, err := s.taskPR(ctx, fix)
	if err != nil || pr == 0 {
		return false, nil, err
	}
	if lost, err = s.d.CIFixes.Broken(ctx, p, pr); err != nil {
		return false, fmt.Errorf("read PR #%d of the fix task %s: %w", pr, id, err), nil
	}
	return lost, nil, nil
}

// replaceFix points h at the open fix task of the red head, else at a new one, in one transaction; a head whose own
// fix task ended gets no second one, and a hold that moved on meanwhile is left alone.
func (s *Scheduler) replaceFix(ctx context.Context, p config.Project, h model.Hold, head forge.BranchHead, red []string,
	d digest.Digest) (renewal, error, error) {
	out, fix := renewDone, model.TaskID("")
	err := s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		out, fix = renewDone, ""
		holds, err := tx.Holds(ctx, p.Name)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(holds, func(a model.Hold) bool { return a.ID == h.ID && a.FixTask == h.FixTask }) {
			return nil
		}
		own, had, err := fixOfHead(ctx, tx, p.Name, head.SHA)
		if err != nil {
			return err
		}
		if had && (own.ID == h.FixTask || own.State.Terminal() || own.State == model.TaskFailed) {
			out = renewNone
			return nil
		}
		id := own.ID
		if !had {
			title := CIFixTitle + p.Base + ": " + strings.Join(red, ", ")
			if id, err = newCIFix(ctx, tx, p, title, d, head); err != nil {
				return err
			}
		}
		fix = id
		return tx.SetHoldFix(ctx, h.ID, id)
	})
	if err != nil {
		return renewNone, nil, fmt.Errorf("renew the fix task of ci hold %s: %w", h.ID, err)
	}
	if fix != "" {
		s.logFor(p.Name, fix, "").InfoContext(ctx, CIFixRenewedLog, "hold", h.ID, "sha", head.SHA, "old", h.FixTask)
	}
	return out, nil, nil
}

// fixOfHead is the newest task of project a ci hold queued for the red base head sha; had is false when none.
func fixOfHead(ctx context.Context, tx *store.Tx, project, sha string) (fix model.Task, had bool, err error) {
	tasks, err := tx.ProjectTasks(ctx, project)
	if err != nil {
		return model.Task{}, false, err
	}
	for _, t := range tasks {
		if t.FoundBy != model.FoundByCIMain {
			continue
		}
		evs, err := tx.TaskEventsOfType(ctx, t.ID, model.EventFixOrigin)
		if err != nil {
			return model.Task{}, false, err
		}
		if slices.ContainsFunc(evs, func(ev model.Event) bool { return ev.Attrs[model.AttrHead] == sha }) {
			fix, had = t, true
		}
	}
	return fix, had, nil
}
