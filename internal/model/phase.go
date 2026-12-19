package model

import (
	"errors"
	"fmt"
	"slices"
)

// ErrPhaseTransition is returned for a phase change that PhaseTransitions does not list; it also wraps ErrTransition.
var ErrPhaseTransition = errors.New("model: phase transition not in the table")

// TaskPhase is the situation a task is in, finer than its TaskState: each phase belongs to exactly one state. The
// store keeps it with every write and refuses a change outside PhaseTransitions; the scheduler's restart resumes
// each task by it (see docs/dev/spec/model.md "Task phases").
type TaskPhase string

// The task phases.
const (
	PhaseBacklog      TaskPhase = "backlog"
	PhaseQueued       TaskPhase = "queued"
	PhaseStarting     TaskPhase = "starting"
	PhaseWorking      TaskPhase = "working"
	PhaseGateFix      TaskPhase = "gate_fix"
	PhaseWaitingOwner TaskPhase = "waiting_owner"
	PhasePROpen       TaskPhase = "pr_open"
	PhaseGateWaitCI   TaskPhase = "gate_wait_ci"
	PhaseGateReview   TaskPhase = "gate_review"
	PhaseGateReady    TaskPhase = "gate_ready"
	PhaseWaitingGo    TaskPhase = "waiting_go"
	PhaseMergeLocked  TaskPhase = "merge_locked"
	PhaseMerging      TaskPhase = "merging"
	PhaseMergeHook    TaskPhase = "merge_hook"
	PhasePostMerge    TaskPhase = "post_merge"
	PhasePaused       TaskPhase = "paused"
	PhaseDone         TaskPhase = "done"
	PhaseFailed       TaskPhase = "failed"
	PhaseCanceled     TaskPhase = "canceled"
)

// AllTaskPhases lists every TaskPhase.
var AllTaskPhases = []TaskPhase{
	PhaseBacklog, PhaseQueued, PhaseStarting, PhaseWorking, PhaseGateFix, PhaseWaitingOwner, PhasePROpen,
	PhaseGateWaitCI, PhaseGateReview, PhaseGateReady, PhaseWaitingGo, PhaseMergeLocked, PhaseMerging, PhaseMergeHook,
	PhasePostMerge, PhasePaused, PhaseDone, PhaseFailed, PhaseCanceled,
}

// ParseTaskPhase reads a stored task phase; an unknown value is ErrUnknownValue.
func ParseTaskPhase(s string) (TaskPhase, error) { return parse("task phase", s, AllTaskPhases) }

var phaseStates = map[TaskPhase]TaskState{
	PhaseBacklog:      TaskBacklog,
	PhaseQueued:       TaskQueued,
	PhaseStarting:     TaskQueued,
	PhaseWorking:      TaskRunning,
	PhaseGateFix:      TaskRunning,
	PhaseWaitingOwner: TaskNeedsOwner,
	PhasePROpen:       TaskGating,
	PhaseGateWaitCI:   TaskGating,
	PhaseGateReview:   TaskGating,
	PhaseGateReady:    TaskGating,
	PhaseWaitingGo:    TaskGating,
	PhaseMergeLocked:  TaskGating,
	PhaseMerging:      TaskGating,
	PhaseMergeHook:    TaskPostMerge,
	PhasePostMerge:    TaskPostMerge,
	PhasePaused:       TaskPaused,
	PhaseDone:         TaskDone,
	PhaseFailed:       TaskFailed,
	PhaseCanceled:     TaskCanceled,
}

// State is the one TaskState phase p belongs to; an unknown phase has none ("").
func (p TaskPhase) State() TaskState { return phaseStates[p] }

// gatePhases are the phases of a gating task; a gate read may move between any two of them.
var gatePhases = []TaskPhase{
	PhasePROpen, PhaseGateWaitCI, PhaseGateReview, PhaseGateReady, PhaseWaitingGo, PhaseMergeLocked, PhaseMerging,
}

// gateEntries are the gate phases a task enters gating in: its loop state may still hold a gate wait, a review, a
// ready head or a go from an earlier round, never a merge in flight or a held merge.
var gateEntries = []TaskPhase{PhasePROpen, PhaseGateWaitCI, PhaseGateReview, PhaseGateReady, PhaseWaitingGo}

// PhaseTransitions is the table of allowed phase changes; a change to the same phase is no transition.
var PhaseTransitions = map[TaskPhase][]TaskPhase{
	PhaseBacklog:      {PhaseQueued, PhaseCanceled},
	PhaseQueued:       {PhaseStarting, PhaseWorking, PhaseGateFix, PhasePaused, PhaseCanceled, PhaseBacklog},
	PhaseStarting:     {PhaseQueued, PhaseWorking, PhaseGateFix, PhasePaused, PhaseCanceled, PhaseBacklog},
	PhaseWorking:      workerNext(PhaseGateFix),
	PhaseGateFix:      workerNext(PhaseWorking),
	PhaseWaitingOwner: {PhaseQueued, PhaseWorking, PhaseGateFix, PhaseDone, PhaseCanceled},
	PhasePROpen:       gateNext(PhasePROpen),
	PhaseGateWaitCI:   gateNext(PhaseGateWaitCI),
	PhaseGateReview:   gateNext(PhaseGateReview),
	PhaseGateReady:    gateNext(PhaseGateReady),
	PhaseWaitingGo:    gateNext(PhaseWaitingGo),
	PhaseMergeLocked:  gateNext(PhaseMergeLocked),
	PhaseMerging:      gateNext(PhaseMerging),
	PhaseMergeHook:    append([]TaskPhase{PhasePostMerge, PhaseDone, PhaseWaitingOwner}, gateEntries...),
	PhasePostMerge:    append([]TaskPhase{PhaseMergeHook, PhaseDone, PhaseWaitingOwner}, gateEntries...),
	PhasePaused:       {PhaseQueued, PhaseStarting, PhaseWorking, PhaseGateFix, PhaseCanceled},
	PhaseFailed:       {PhaseQueued, PhaseStarting, PhaseCanceled},
}

// workerNext is what a running phase may move to: the other running phase, gating, a handover or an end.
func workerNext(other TaskPhase) []TaskPhase {
	return append([]TaskPhase{other, PhaseQueued, PhaseWaitingOwner, PhasePaused, PhaseDone, PhaseFailed,
		PhaseCanceled}, gateEntries...)
}

// gateNext is what a gating phase may move to: any other gate phase, back to the worker, post_merge (a merge's lease
// ends before its result is applied) or an end; only a merge in flight moves on to its hook.
func gateNext(p TaskPhase) []TaskPhase {
	out := slices.DeleteFunc(slices.Clone(gatePhases), func(q TaskPhase) bool { return q == p })
	out = append(out, PhaseWorking, PhaseGateFix, PhasePostMerge, PhaseDone, PhaseWaitingOwner, PhasePaused,
		PhaseFailed, PhaseCanceled)
	if p == PhaseMerging {
		out = append(out, PhaseMergeHook)
	}
	return out
}

// CanTransitionPhase reports whether the table allows from -> to; the same phase is always allowed.
func CanTransitionPhase(from, to TaskPhase) bool {
	return from == to || slices.Contains(PhaseTransitions[from], to)
}

// PhaseTransitionError is the error of a refused change from -> to; it wraps ErrPhaseTransition and ErrTransition.
func PhaseTransitionError(from, to TaskPhase) error {
	return fmt.Errorf("%w (%w): phase %q -> %q; allowed from %q: %v", ErrPhaseTransition, ErrTransition, from, to,
		from, PhaseTransitions[from])
}
