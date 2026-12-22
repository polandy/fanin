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

// The stop of a gate that cannot reach a verdict (see SCENARIOS GH-20).
const (
	// BrokenGateReason leads the reason of the stop hold a broken gate sets.
	BrokenGateReason = "broken gate "
	// BrokenGateLiftedNote ends the hold_lifted detail of a broken gate hold a green gate of its PR lifted.
	BrokenGateLiftedNote = "a later gate of the PR is green"
	// GateBroken is logged when a gate that cannot reach a verdict stops its project.
	GateBroken = "sched: the gate cannot reach a verdict, the project is held"
)

// gateBroken hands the run's task to the owner with why and, in the same transaction, sets a stop hold on p, so no
// fresh worker starts and nothing merges until the owner lifts it; an active stop hold of p is reused.
func (s *GateControl) gateBroken(ctx context.Context, p config.Project, run model.Run, pr int, why string) error {
	ref := "#" + strconv.Itoa(pr)
	var id string
	err := s.host.askOwnerWith(ctx, p, run, model.StopGate, func(ctx context.Context, tx *store.Tx) (string, error) {
		var err error
		if id, err = stopHold(ctx, tx, p.Name, BrokenGateReason+ref+": "+why); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s%s: %s; new workers and merges held for all slots until 'fanin hold lift %s'",
			GateErrorDetail, ref, why, id), nil
	})
	if err != nil {
		return err
	}
	s.logFor(p.Name, run.TaskID, run.ID).ErrorContext(ctx, GateBroken, "pr", ref, "hold", id)
	return nil
}

// stopHold returns the id of project's active stop hold, setting one with reason when there is none.
func stopHold(ctx context.Context, tx *store.Tx, project, reason string) (string, error) {
	hs, err := tx.Holds(ctx, project)
	if err != nil {
		return "", err
	}
	for _, h := range hs {
		if h.Kind == model.HoldStop {
			return h.ID, nil
		}
	}
	return tx.SetHold(ctx, model.Hold{Project: project, Kind: model.HoldStop, Reason: reason})
}

// liftBrokenGate lifts the project's stop hold that a broken gate of PR pr set, once a gate of that PR is green; a
// stop hold with any other reason, or of another PR, stays (see SCENARIOS GH-92).
func (s *GateControl) liftBrokenGate(ctx context.Context, p config.Project, pr int) error {
	prefix := BrokenGateReason + "#" + strconv.Itoa(pr) + ":"
	return s.d.Store.Transition(ctx, func(ctx context.Context, tx *store.Tx) error {
		hs, err := tx.Holds(ctx, p.Name)
		if err != nil {
			return err
		}
		for _, h := range hs {
			if h.Kind == model.HoldStop && strings.HasPrefix(h.Reason, prefix) {
				return tx.LiftHoldBecause(ctx, h.ID, BrokenGateLiftedNote)
			}
		}
		return nil
	})
}

// greenGate drops the waits of task, binds its ready head and lifts the broken gate hold of PR pr, as a green gate does.
func (s *GateControl) greenGate(ctx context.Context, p config.Project, task model.TaskID, pr int, head string) error {
	delete(s.host.slotWaiting(), task)
	delete(s.host.drainHeldWaits(), task)
	delete(s.sharedReds, task)
	s.host.bindReady(task, head)
	return s.liftBrokenGate(ctx, p, pr)
}
