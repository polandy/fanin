package sched

import (
	"context"
	"fmt"

	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// DerivePhase is the phase task is in by its state, its stored loop state and its activity leases (of any task;
// only its own count). It reads nothing else, so a backfill and every write derive the same phase.
func DerivePhase(task model.Task, loop store.LoopState, leases []store.Lease) model.TaskPhase {
	held := map[model.LeaseKind]bool{}
	for _, l := range leases {
		if l.TaskID == task.ID {
			held[l.Kind] = true
		}
	}
	switch task.State {
	case model.TaskBacklog:
		return model.PhaseBacklog
	case model.TaskQueued:
		if held[model.LeasePick] {
			return model.PhaseStarting
		}
		return model.PhaseQueued
	case model.TaskRunning:
		if loop.GatedHead != "" {
			return model.PhaseGateFix
		}
		return model.PhaseWorking
	case model.TaskGating:
		return gatingPhase(loop, held)
	case model.TaskPostMerge:
		if held[model.LeaseMerge] {
			return model.PhaseMergeHook
		}
		return model.PhasePostMerge
	case model.TaskNeedsOwner:
		return model.PhaseWaitingOwner
	case model.TaskPaused:
		return model.PhasePaused
	case model.TaskDone:
		return model.PhaseDone
	case model.TaskFailed:
		return model.PhaseFailed
	case model.TaskCanceled:
		return model.PhaseCanceled
	}
	return ""
}

// gatingPhase is the phase of a gating task: the merge first, then the pre-go check, the review, the go wait and
// the gate wait; a task with none of them has a PR whose gate was not read yet. A merge lease alone is no merge in
// flight: the loop's Merging carries it, so the stored phase gives Merging back exactly (SCENARIOS RP-52).
func gatingPhase(loop store.LoopState, held map[model.LeaseKind]bool) model.TaskPhase {
	verdictHead := loop.ReadyHead != "" || loop.AskedHead != ""
	switch {
	case loop.Merging:
		return model.PhaseMerging
	case loop.Held:
		return model.PhaseMergeLocked
	case loop.Phase == loopChecking || held[model.LeasePreGo]:
		return model.PhaseGateReady
	case held[model.LeaseReview]:
		return model.PhaseGateReview
	case verdictHead && loop.GoStands:
		return model.PhaseGateReady
	case verdictHead:
		return model.PhaseWaitingGo
	case loop.Gate != nil || loop.Phase != "" || loop.GoStands:
		return model.PhaseGateWaitCI
	}
	return model.PhasePROpen
}

// phaser is the store's store.Phaser: it derives with DerivePhase and counts a refused change; the failed write
// carries the error to the step (SCENARIOS RP-49).
type phaser struct {
	stats *metrics.Loop
}

// Derive implements store.Phaser.
func (phaser) Derive(task model.Task, loop store.LoopState, leases []store.Lease) model.TaskPhase {
	return DerivePhase(task, loop, leases)
}

// Refused implements store.Phaser: it counts the refused change.
func (p phaser) Refused(context.Context, model.TaskID, model.TaskPhase, model.TaskPhase) {
	p.stats.PhaseViolation()
}

// startPhases installs the phaser on the store, backfills the tasks without a phase, then reads the event cursors;
// Run calls it first (SCENARIOS RP-46).
func (s *Scheduler) startPhases(ctx context.Context) error {
	s.d.Store.SetPhaser(phaser{stats: s.d.Stats})
	if _, err := s.d.Store.BackfillPhases(ctx); err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	return s.loadCursors(ctx)
}
