package model

import (
	"cmp"
	"fmt"
	"strings"
)

// PRClass says how a project's unmerged PR counts against its PR limits (SCENARIOS CH-8). It is derived from the
// task's state and holds, never stored.
type PRClass string

// The PR classes.
const (
	// ClassActive is a PR whose task runs, gates or is queued for its own resume.
	ClassActive PRClass = "active"
	// ClassParked is a PR whose task waits on a trigger: paused, needs_owner, failed, or gating with its merge held.
	ClassParked PRClass = "parked"
	// ClassFree is a PR that no longer counts: done, canceled or merging.
	ClassFree PRClass = "free"
)

// Unpark names what moves a parked PR on again.
type Unpark string

// The unpark triggers.
const (
	// UnparkFix is the merge of the fix task of a test that was red outside the PR's diff.
	UnparkFix Unpark = "fix_merged"
	// UnparkHold is the lift of the hold that stops the PR's merge.
	UnparkHold Unpark = "hold_lifted"
	// UnparkCatchUp is the catch-up after the next merge, for a PR in conflict after its nudges.
	UnparkCatchUp Unpark = "catch_up"
	// UnparkOwner is the owner's answer: budget, environment, decision or conflict.
	UnparkOwner Unpark = "owner"
)

// OpenPR is a PR that a started, unmerged task of a project holds open (see SCENARIOS CH-8). PR is 0 for a started
// chain task that has no PR yet.
type OpenPR struct {
	Task   TaskID
	PR     int
	Branch string
	Class  PRClass
	// Paths are the task's allowed_paths, for the disjoint check of max_active_prs_disjoint (SCENARIOS PK-12).
	Paths []string
	// Reason and Unpark say why a parked PR waits and what unparks it; both are empty for an active one.
	Reason string
	Unpark Unpark
}

// Label names the PR for a reason line.
func (o OpenPR) Label() string {
	if o.PR == 0 {
		return "of " + string(o.Task)
	}
	return fmt.Sprintf("#%d of %s", o.PR, o.Task)
}

// WaitReason says why a task waits behind the active PR o, for the board and the overview.
func (o OpenPR) WaitReason() string {
	return fmt.Sprintf("waits (active PR %s)", o.Label())
}

// HeldPR returns the PR task t holds open: the newest done_pr its runs report, else the PR it continues once it has
// a run. A started chain task without a PR holds an empty one. A done, canceled or merging task holds none, nor
// does a task that never started. The class is left for ClassOf.
func HeldPR(t Task, runs []Run) (OpenPR, bool) {
	if t.State.Terminal() || t.State == TaskPostMerge || len(runs) == 0 {
		return OpenPR{}, false
	}
	for i := len(runs) - 1; i >= 0; i-- {
		if r := runs[i].Result; r != nil && r.Kind == ResultDonePR && r.PR > 0 {
			return OpenPR{Task: t.ID, PR: r.PR, Branch: cmp.Or(runs[i].Branch, r.Branch), Paths: t.AllowedPaths}, true
		}
	}
	if t.PR > 0 {
		return OpenPR{Task: t.ID, PR: t.PR, Branch: t.Branch, Paths: t.AllowedPaths}, true
	}
	if len(t.After) > 0 {
		return OpenPR{Task: t.ID, Paths: t.AllowedPaths}, true
	}
	return OpenPR{}, false
}

// ClassOf returns the class of the PR a task in state holds; mergeHeld is true when a hold stops its merge.
func ClassOf(state TaskState, mergeHeld bool) PRClass {
	switch state {
	case TaskPaused, TaskNeedsOwner, TaskFailed:
		return ClassParked
	case TaskGating:
		if mergeHeld {
			return ClassParked
		}
		return ClassActive
	case TaskRunning, TaskQueued:
		return ClassActive
	}
	return ClassFree
}

// The default PR limits, used where a project's config is not at hand.
const (
	DefaultMaxActivePRs = 1
	DefaultMaxParkedPRs = 2
	// DefaultFixLaneSlots is fix_lane_slots when the config does not set it.
	DefaultFixLaneSlots = 2
)

// Limits are a project's PR limits.
type Limits struct {
	// Active is max_active_prs and Parked is max_parked_prs.
	Active, Parked int
	// Disjoint is max_active_prs_disjoint; Apart tells two allowed_paths lists apart, and nil never does (PK-12).
	Disjoint int
	Apart    func(a, b []string) bool
}

// Admission is the verdict of Admit.
type Admission struct {
	// Admit is true when the task may start.
	Admit bool
	// Wait is the active PR a refused task waits behind.
	Wait OpenPR
	// Ceiling is true when the refusal is the parked ceiling; Wait is then empty.
	Ceiling bool
	// Parked are the parked PRs that hold the ceiling, set with Ceiling.
	Parked []OpenPR
	// Waiting are the parked PRs that wait on a hold or a fix and so do not count, set with Ceiling.
	Waiting []OpenPR
}

// Reason says why the task waits, for the board, the log and the overview.
func (a Admission) Reason() string {
	if a.Ceiling {
		reason := "waits (parked ceiling reached: " + prLabels(a.Parked)
		if len(a.Waiting) > 0 {
			reason += "; not counted, waiting on a hold or fix: " + prLabels(a.Waiting)
		}
		return reason + ")"
	}
	return a.Wait.WaitReason()
}

// prLabels joins the labels of prs for a reason.
func prLabels(prs []OpenPR) string {
	labels := make([]string, len(prs))
	for i, o := range prs {
		labels[i] = "PR " + o.Label()
	}
	return strings.Join(labels, ", ")
}

// Admit decides whether ready task t may start (SCENARIOS CH-8). A fix-lane task, a plan task and a task that
// continues a held PR (its own, or one it names by PR or branch) start whatever the counts. A high task passes the
// parked ceiling but not the active limit. Any other task needs fewer active PRs than limits.Active and fewer parked
// ones than limits.Parked; the active limit is checked first. Below limits.Disjoint a task whose allowed_paths are
// apart from those of every active PR passes the active limit (SCENARIOS PK-12). Only a PR the owner unparks counts as parked; one that
// waits on a hold or a fix is named in the reason but never raises the ceiling (SCENARIOS CH-38).
func Admit(t Task, prs []OpenPR, limits Limits, fixLane bool) Admission {
	if fixLane || t.FixLane || t.Shape == ShapePlan {
		return Admission{Admit: true}
	}
	var parked, waiting, active []OpenPR
	for _, o := range prs {
		if o.Task == t.ID || (t.PR > 0 && t.PR == o.PR) || (t.Branch != "" && t.Branch == o.Branch) {
			return Admission{Admit: true}
		}
		switch o.Class {
		case ClassActive:
			active = append(active, o)
		case ClassParked:
			if o.Unpark == UnparkOwner {
				parked = append(parked, o)
			} else {
				waiting = append(waiting, o)
			}
		}
	}
	if len(active) >= limits.Active {
		if wait, ok := disjointWait(t, active, limits); ok {
			return Admission{Wait: wait}
		}
	}
	if len(parked) >= limits.Parked && t.Priority != PriorityHigh {
		return Admission{Ceiling: true, Parked: parked, Waiting: waiting}
	}
	return Admission{Admit: true}
}

// disjointWait returns the active PR t waits behind at the active limit: none when t is below limits.Disjoint and
// apart from every active PR, else the first overlapping one, else the first.
func disjointWait(t Task, active []OpenPR, limits Limits) (OpenPR, bool) {
	if len(active) < limits.Disjoint && limits.Apart != nil {
		for _, o := range active {
			if !limits.Apart(t.AllowedPaths, o.Paths) {
				return o, true
			}
		}
		return OpenPR{}, false
	}
	if len(active) == 0 {
		return OpenPR{}, true
	}
	return active[0], true
}

// HoldsSlot reports whether run r of task t counts against max_parallel (SCENARIOS CH-9, AW-30): the worker must be
// starting, working or stalled, so a task that waits on the owner, gates or merges takes no slot.
func HoldsSlot(t Task, r Run) bool {
	switch r.State {
	case RunStarting, RunWorking, RunStalled:
	default:
		return false
	}
	switch t.State {
	case TaskNeedsOwner, TaskPaused, TaskGating, TaskPostMerge:
		return false
	}
	return true
}
