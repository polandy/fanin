package sched

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/polandy/fanin/internal/metrics"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// PhaseViolationLog is the error line of a phase change the transition table does not list (shadow mode).
const PhaseViolationLog = "sched: phase transition outside the table"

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
// the gate wait; a task with none of them has a PR whose gate was not read yet.
func gatingPhase(loop store.LoopState, held map[model.LeaseKind]bool) model.TaskPhase {
	switch {
	case loop.Merging || held[model.LeaseMerge]:
		return model.PhaseMerging
	case loop.Held != "":
		return model.PhaseMergeLocked
	case loop.Phase == loopChecking || held[model.LeasePreGo]:
		return model.PhaseGateReady
	case held[model.LeaseReview]:
		return model.PhaseGateReview
	case loop.ReadyHead != "" && loop.GoStands:
		return model.PhaseGateReady
	case loop.ReadyHead != "":
		return model.PhaseWaitingGo
	case loop.Gate != nil || loop.Phase != "" || loop.GoStands:
		return model.PhaseGateWaitCI
	}
	return model.PhasePROpen
}

// phaser is the store's store.Phaser: it derives with DerivePhase and logs and counts a change outside the table.
type phaser struct {
	log   *slog.Logger
	stats *metrics.Loop
}

// Derive implements store.Phaser.
func (phaser) Derive(task model.Task, loop store.LoopState, leases []store.Lease) model.TaskPhase {
	return DerivePhase(task, loop, leases)
}

// Violation implements store.Phaser: shadow mode logs and counts, never blocks.
func (p phaser) Violation(ctx context.Context, task model.TaskID, from, to model.TaskPhase) {
	p.stats.PhaseViolation()
	p.log.ErrorContext(ctx, PhaseViolationLog, "task_id", task, "from", string(from), "to", string(to),
		"err", model.PhaseTransitionError(from, to))
}

// startPhases installs the phaser on the store, backfills the tasks without a phase, then reads the event cursors;
// Run calls it first (SCENARIOS RP-46).
func (s *Scheduler) startPhases(ctx context.Context) error {
	s.d.Store.SetPhaser(phaser{log: s.d.Log, stats: s.d.Stats})
	if _, err := s.d.Store.BackfillPhases(ctx); err != nil {
		return fmt.Errorf("sched: %w", err)
	}
	return s.loadCursors(ctx)
}
