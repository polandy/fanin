package model

import (
	"cmp"
	"fmt"
	"slices"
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
	// UnparkReserve is the merge of the tasks that hold lower numbers of the PR's gapless series (SCENARIOS CH-76).
	UnparkReserve Unpark = "reserve_merged"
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
	// Ready is true for a PR whose task reported it and gates or merges it with no hold; Priority is the task's
	// PriorityOrder. Both rank which of two clashing PRs keeps a slot.
	Ready    bool
	Priority int
	// Reason and Unpark say why a parked PR waits and what unparks it; both are empty for an active one.
	Reason string
	Unpark Unpark
	// RedGate is true when the PR's newest gate verdict is red; Running is true when a run of its task works.
	RedGate, Running bool
	// Paths are the holder's allowed_paths, which a serial_parallel disjoint project compares (SCENARIOS CH-60).
	Paths []string
	// Lane is the holder's lane and FixLane marks a fix-lane holder, which holds no lane (SCENARIOS CH-64).
	Lane    string
	FixLane bool
	// AwaitsOwner marks a holder whose next step is the owner's (model.AwaitsOwner): a serial_parallel project frees
	// its lane or place and keeps only its reservation (SCENARIOS CH-77, CH-107).
	AwaitsOwner bool
	// Files are the files the holder's PR changes, set with FilesRead once a read answered; without it the
	// reservation is Paths (SCENARIOS CH-108).
	Files     []string
	FilesRead bool
	// StackOn is the task whose PR branch the holder's branch builds on; the two never wait on each other (CH-79).
	StackOn TaskID
	// Queued marks a holder that waits for its own next run, such as a resumed one.
	Queued bool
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
			return OpenPR{Task: t.ID, PR: r.PR, Branch: cmp.Or(runs[i].Branch, r.Branch)}, true
		}
	}
	if t.PR > 0 {
		return OpenPR{Task: t.ID, PR: t.PR, Branch: t.Branch}, true
	}
	if len(t.After) > 0 {
		return OpenPR{Task: t.ID}, true
	}
	return OpenPR{}, false
}

// HeldOpen is HeldPR that, in a serial project, also holds a started task whose newest run is live (SCENARIOS CH-58).
func HeldOpen(t Task, runs []Run, serial bool) (OpenPR, bool) {
	if o, ok := HeldPR(t, runs); ok || !serial {
		return o, ok
	}
	if t.State.Terminal() || t.State == TaskPostMerge || t.State == TaskQueued || len(runs) == 0 ||
		runs[len(runs)-1].State.Terminal() {
		return OpenPR{}, false
	}
	return OpenPR{Task: t.ID}, true
}

// ClassOf returns the class of the PR a task in state holds; mergeHeld is true when a hold stops its merge and
// undriven when nothing drives the task, which parks it for the owner's repair (SCENARIOS WD-30).
func ClassOf(state TaskState, mergeHeld, undriven bool) PRClass {
	switch state {
	case TaskGating, TaskRunning, TaskQueued:
		if undriven {
			return ClassParked
		}
	}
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
	// Serial is the project's serial setting: any open PR of another task holds the project (SCENARIOS CH-58).
	Serial bool
	// Disjoint is serial_parallel disjoint: a serial project admits a task whose paths overlap no holder's, up to
	// Slots (max_parallel) holders; Overlap judges two path lists, nil overlapping all (SCENARIOS CH-60).
	Disjoint bool
	// Optimistic is serial_parallel optimistic: a serial project admits any task, whatever its paths, up to Slots
	// holders (SCENARIOS CH-91).
	Optimistic bool
	Slots      int
	Overlap    PathsOverlap
	// Lanes are the lane names of serial_parallel lanes and DefaultLane the lane of a task or holder whose lane is
	// none of them: a serial project admits one task per lane, whatever the other lanes hold (SCENARIOS CH-64, CH-69).
	Lanes       []string
	DefaultLane string
}

// Parallel reports whether a serial project runs serial_parallel lanes, disjoint or optimistic.
func (l Limits) Parallel() bool {
	return l.Serial && (len(l.Lanes) > 0 || l.Disjoint || l.Optimistic)
}

// LaneOf returns lane when it is one of the limits' lanes, else the default lane.
func (l Limits) LaneOf(lane string) string {
	if slices.Contains(l.Lanes, lane) {
		return lane
	}
	return l.DefaultLane
}

// PathsOverlap reports whether two allowed_paths lists may name a common file; an empty list overlaps every list.
type PathsOverlap func(a, b []string) bool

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
	// Serial is true when the refusal is the serial rule; Wait is then the task that holds the project.
	Serial bool
	// Overlap is a serial_parallel disjoint refusal for paths shared with Wait; Unscoped marks a task without
	// allowed_paths, which never counts as disjoint. Holders, when set, is the count that fills max_parallel
	// (SCENARIOS CH-60), with Optimistic under serial_parallel optimistic (SCENARIOS CH-92).
	Overlap, Unscoped bool
	Holders           int
	Optimistic        bool
	// Lane is the busy lane of a serial_parallel lanes refusal; Wait holds it (SCENARIOS CH-64).
	Lane string
	// Reserved is the first file of Wait's reservation that the task may touch; Wait waits on the owner
	// (SCENARIOS CH-108).
	Reserved string
	// OwnerCap is a Ceiling of max_parked_prs (Cap) holders that wait on the owner, named in Parked (SCENARIOS CH-109).
	OwnerCap bool
	Cap      int
}

// LaneBusy is the waiting line of a task whose lane holder is busy (SCENARIOS CH-64).
func LaneBusy(holder TaskID, lane string) string {
	return fmt.Sprintf("waits on %s: lane %s busy", holder, lane)
}

// ReservedBy is the waiting line of a task behind the reservation of holder, which waits for the owner
// (SCENARIOS CH-108).
func ReservedBy(holder TaskID, file string) string {
	return fmt.Sprintf("waits on %s: it waits for the owner and holds %s", holder, file)
}

// Reason says why the task waits, for the board, the log and the overview.
func (a Admission) Reason() string {
	switch {
	case a.Reserved != "":
		return ReservedBy(a.Wait.Task, a.Reserved)
	case a.OwnerCap:
		ids := make([]string, len(a.Parked))
		for i, o := range a.Parked {
			ids[i] = string(o.Task)
		}
		return fmt.Sprintf("waits (%d tasks wait for the owner, max_parked_prs is %d: %s)", len(a.Parked), a.Cap,
			strings.Join(ids, ", "))
	case a.Lane != "":
		return LaneBusy(a.Wait.Task, a.Lane)
	case a.Unscoped:
		return fmt.Sprintf("waits (serial project: %s is open; a task without allowed_paths runs alone)", a.Wait.Task)
	case a.Overlap:
		return fmt.Sprintf("waits (serial project: paths overlap %s)", a.Wait.Task)
	case a.Holders > 0:
		return fmt.Sprintf("waits (serial project: %d tasks hold it, max_parallel reached)", a.Holders)
	}
	if a.Serial && a.Wait.PR == 0 {
		return fmt.Sprintf("waits (serial project: %s is open)", a.Wait.Task)
	}
	if a.Serial {
		return fmt.Sprintf("waits (serial project: PR %s is open)", a.Wait.Label())
	}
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
// continues a held PR (its own, or one it names by PR or branch) start whatever the counts; a lanes project has its
// own rule (admitInLanes). A high task passes the parked ceiling but not the active limit. In a serial project any
// other open PR refuses it, whatever its class or priority (SCENARIOS CH-58), unless limits.Disjoint or
// limits.Optimistic lets serialBeside admit it (SCENARIOS CH-60, CH-91). Any other task needs fewer active PRs than
// limits.Active and fewer parked ones than limits.Parked; the active limit is checked first. Only a PR the owner
// unparks counts as parked; one that waits on a hold or a fix is named in the reason but never raises the ceiling
// (SCENARIOS CH-38).
func Admit(t Task, prs []OpenPR, limits Limits, fixLane bool) Admission {
	if fixLane || t.FixLane || t.Shape == ShapePlan {
		return Admission{Admit: true}
	}
	prs = withoutStackPartners(t.ID, prs)
	prs, refusal, refused := besideOwnerWaits(t, prs, limits)
	if refused {
		return refusal
	}
	if limits.Serial && len(limits.Lanes) > 0 {
		return admitInLanes(t, prs, limits)
	}
	if slices.ContainsFunc(prs, t.continues) {
		return Admission{Admit: true}
	}
	if limits.Serial && len(prs) > 0 {
		return serialBeside(t, prs, limits)
	}
	var active int
	var parked, waiting []OpenPR
	var first OpenPR
	for _, o := range prs {
		switch o.Class {
		case ClassActive:
			if active == 0 {
				first = o
			}
			active++
		case ClassParked:
			if o.Unpark == UnparkOwner {
				parked = append(parked, o)
			} else {
				waiting = append(waiting, o)
			}
		}
	}
	switch {
	case active >= limits.Active:
		return Admission{Wait: first}
	case len(parked) >= limits.Parked && t.Priority != PriorityHigh:
		return Admission{Ceiling: true, Parked: parked, Waiting: waiting}
	}
	return Admission{Admit: true}
}

// besideOwnerWaits returns prs without the holders that wait on the owner for a new task t of a serial_parallel
// project, or the refusal of ownerReservations; any other t keeps prs (SCENARIOS CH-107).
func besideOwnerWaits(t Task, prs []OpenPR, limits Limits) ([]OpenPR, Admission, bool) {
	if !limits.Parallel() || slices.ContainsFunc(prs, t.continues) {
		return prs, Admission{}, false
	}
	if a, refused := ownerReservations(t, prs, limits); refused {
		return prs, a, true
	}
	return slices.DeleteFunc(slices.Clone(prs), func(o OpenPR) bool { return o.AwaitsOwner }), Admission{}, false
}

// ownerReservations refuses t at the cap of owner-waiting holders or behind the first such holder whose reservation
// t may touch; any other t passes them (SCENARIOS CH-108, CH-109).
func ownerReservations(t Task, prs []OpenPR, limits Limits) (Admission, bool) {
	if waiting := OwnerCapped(prs, limits); len(waiting) > 0 {
		return Admission{Ceiling: true, OwnerCap: true, Parked: waiting, Cap: limits.Parked}, true
	}
	for _, o := range prs {
		if !o.AwaitsOwner {
			continue
		}
		if f, ok := reservedBy(t, o, limits); ok {
			return Admission{Wait: o, Serial: true, Reserved: f}, true
		}
	}
	return Admission{}, false
}

// OwnerCapped returns the holders of a serial_parallel project that wait on the owner once there are max_parked_prs
// of them, else nil (SCENARIOS CH-109).
func OwnerCapped(prs []OpenPR, limits Limits) []OpenPR {
	if !limits.Parallel() {
		return nil
	}
	var waiting []OpenPR
	for _, o := range prs {
		if o.AwaitsOwner {
			waiting = append(waiting, o)
		}
	}
	if len(waiting) == 0 || len(waiting) < limits.Parked {
		return nil
	}
	return waiting
}

// reservedBy returns the first file of o's reservation that t's allowed_paths may touch: the PR's files once read,
// else o's allowed_paths; a holder with neither reserves nothing (SCENARIOS CH-108).
func reservedBy(t Task, o OpenPR, limits Limits) (string, bool) {
	files := o.Paths
	if o.FilesRead {
		files = o.Files
	}
	for _, f := range files {
		if limits.Overlap == nil || limits.Overlap(t.AllowedPaths, []string{f}) {
			return f, true
		}
	}
	return "", false
}

// serialBeside admits t beside the holders prs of a serial project while fewer than limits.Slots hold it: under
// serial_parallel optimistic any t (SCENARIOS CH-91), under disjoint one whose allowed_paths overlap none of theirs
// (SCENARIOS CH-60).
func serialBeside(t Task, prs []OpenPR, limits Limits) Admission {
	if limits.Optimistic {
		if len(prs) < limits.Slots {
			return Admission{Admit: true}
		}
		return Admission{Wait: prs[0], Serial: true, Holders: len(prs), Optimistic: true}
	}
	if !limits.Disjoint {
		return Admission{Wait: prs[0], Serial: true}
	}
	if len(t.AllowedPaths) == 0 {
		return Admission{Wait: prs[0], Serial: true, Overlap: true, Unscoped: true}
	}
	for _, o := range prs {
		if overlaps(t, o, limits) {
			return Admission{Wait: o, Serial: true, Overlap: true}
		}
	}
	if len(prs) >= limits.Slots {
		return Admission{Wait: prs[0], Serial: true, Holders: len(prs)}
	}
	return Admission{Admit: true}
}

// overlaps reports whether t's allowed_paths may share a file with o's; unknown paths overlap.
func overlaps(t Task, o OpenPR, limits Limits) bool {
	return len(o.Paths) == 0 || limits.Overlap == nil || limits.Overlap(t.AllowedPaths, o.Paths)
}

// continues reports whether t is the holder of o or continues its PR by number or branch.
func (t Task) continues(o OpenPR) bool {
	return o.Task == t.ID || (t.PR > 0 && t.PR == o.PR) || (t.Branch != "" && t.Branch == o.Branch)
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
