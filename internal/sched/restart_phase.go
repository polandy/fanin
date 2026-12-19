package sched

import (
	"fmt"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// resumeRow is what the restart knows of an open task: its stored phase, its loop state and whether a gate timer of
// it is armed.
type resumeRow struct {
	phase     model.TaskPhase
	loop      store.LoopState
	gateArmed bool
}

// resumeAction is what the restart does next for one open task.
type resumeAction string

// The restart's next actions (SCENARIOS RP-50).
const (
	// resumeNothing starts nothing: the task waits for its dispatch, its owner or nothing at all.
	resumeNothing resumeAction = "nothing"
	// resumeTakeResult takes again a result the loop did not take (resumeResult).
	resumeTakeResult resumeAction = "take_result"
	// resumeOwnerWait takes the stored result of a task blocked without status, or holds it for the quota.
	resumeOwnerWait resumeAction = "owner_wait"
	// resumeFirstRead reads a gate whose first read a stop cut off, else applies a go given while fanind was down.
	resumeFirstRead resumeAction = "first_read"
	// resumeGateRead reads the gate now.
	resumeGateRead resumeAction = "gate_read"
	// resumeGateTimer leaves the gate to its armed timer.
	resumeGateTimer resumeAction = "gate_timer"
	// resumeHeldMerge keeps the held merge with its re-gate.
	resumeHeldMerge resumeAction = "held_merge"
	// resumeMergeAgain releases the stale merge lock and runs the merge again.
	resumeMergeAgain resumeAction = "merge"
	// resumeHookEnd ends a merged task by its hook facts or runs the hook.
	resumeHookEnd resumeAction = "post_merge"
)

// phaseResumes names the resume function of every task phase (SCENARIOS RP-50).
var phaseResumes = map[model.TaskPhase]func(resumeRow) resumeAction{
	model.PhaseBacklog:      resumeIdle,
	model.PhaseQueued:       resumeIdle,
	model.PhaseStarting:     resumeIdle,
	model.PhaseWorking:      resumeWorking,
	model.PhaseGateFix:      resumeGateFix,
	model.PhaseWaitingOwner: resumeWaitingOwner,
	model.PhasePROpen:       resumePROpen,
	model.PhaseGateWaitCI:   resumeGateWaitCI,
	model.PhaseGateReview:   resumeGateReview,
	model.PhaseGateReady:    resumeGateReady,
	model.PhaseWaitingGo:    resumeWaitingGo,
	model.PhaseMergeLocked:  resumeMergeLocked,
	model.PhaseMerging:      resumeMerging,
	model.PhaseMergeHook:    resumeMergeHook,
	model.PhasePostMerge:    resumePostMergePhase,
	model.PhasePaused:       resumeIdle,
	model.PhaseDone:         resumeIdle,
	model.PhaseFailed:       resumeIdle,
	model.PhaseCanceled:     resumeIdle,
}

// resumeIdle is the restart of a phase with nothing in flight: backlog, queued, starting (its picker died with the
// process), paused and the ended phases.
func resumeIdle(resumeRow) resumeAction { return resumeNothing }

// resumeWorking takes again a result the stop kept the loop from taking.
func resumeWorking(resumeRow) resumeAction { return resumeTakeResult }

// resumeGateFix is a worker round after a gate turn: as working.
func resumeGateFix(resumeRow) resumeAction { return resumeTakeResult }

// resumeWaitingOwner recovers a task blocked without status whose live run stored a result (AW-57, GH-70).
func resumeWaitingOwner(resumeRow) resumeAction { return resumeOwnerWait }

// resumePROpen is a PR whose gate was never read: read it when the read was cut off, else apply a go given meanwhile.
func resumePROpen(resumeRow) resumeAction { return resumeFirstRead }

// resumeGateWaitCI is a gate wait: its armed timer reads next, else the gate is read now.
func resumeGateWaitCI(r resumeRow) resumeAction { return gateResume(r) }

// resumeGateReview is a review in flight; the start applies or reruns the review itself, and the gate resumes by its
// loop state.
func resumeGateReview(r resumeRow) resumeAction { return gateResume(r) }

// resumeGateReady is a ready gate with a pre-go check in flight or a standing go: as a gate wait.
func resumeGateReady(r resumeRow) resumeAction { return gateResume(r) }

// resumeWaitingGo is a ready head waiting for the go; without a gate state or a read in flight it is a first read.
func resumeWaitingGo(r resumeRow) resumeAction { return gateResume(r) }

// resumeMergeLocked keeps the held merge.
func resumeMergeLocked(resumeRow) resumeAction { return resumeHeldMerge }

// resumeMerging runs the cut-off merge again; it reads the PR first (RP-6).
func resumeMerging(resumeRow) resumeAction { return resumeMergeAgain }

// resumeMergeHook is a hook a stop cut off: its hook facts decide, as in post_merge.
func resumeMergeHook(resumeRow) resumeAction { return resumeHookEnd }

// resumePostMergePhase ends a merged task by its hook facts.
func resumePostMergePhase(resumeRow) resumeAction { return resumeHookEnd }

// gateResume is a first read for a gate with neither a read in flight, a gate state nor a standing go; any other
// gate is left to its armed timer or read now.
func gateResume(r resumeRow) resumeAction {
	switch {
	case r.loop.Phase == "" && r.loop.Gate == nil && !r.loop.GoStands:
		return resumeFirstRead
	case r.gateArmed:
		return resumeGateTimer
	}
	return resumeGateRead
}

// planResume is the next action of row's phase; a phase without a resume function is ErrPhaseMismatch.
func planResume(r resumeRow) (resumeAction, error) {
	fn, ok := phaseResumes[r.phase]
	if !ok {
		return "", fmt.Errorf("%w: unknown phase %q", ErrPhaseMismatch, r.phase)
	}
	return fn(r), nil
}
