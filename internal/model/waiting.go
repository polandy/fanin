package model

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// WaitKind names why a queued task does not start (SCENARIOS UI-R15).
type WaitKind string

// The wait kinds.
const (
	WaitActivePR      WaitKind = "active_pr"
	WaitParkedCeiling WaitKind = "parked_ceiling"
	WaitProjectPaused WaitKind = "project_paused"
	WaitHold          WaitKind = "hold"
	WaitSlotsBusy     WaitKind = "slots_busy"
	WaitPredecessor   WaitKind = "predecessor"
	WaitOwnerQuestion WaitKind = "owner_question"
	WaitFixLane       WaitKind = "fix_lane"
	WaitDuplicate     WaitKind = "duplicate"
	WaitModelQuota    WaitKind = "model_quota"
	WaitHost          WaitKind = "host"
	WaitHostFull      WaitKind = "host_full"
)

// AllWaitKinds lists every WaitKind.
var AllWaitKinds = []WaitKind{WaitActivePR, WaitParkedCeiling, WaitProjectPaused, WaitHold, WaitSlotsBusy,
	WaitPredecessor, WaitOwnerQuestion, WaitFixLane, WaitDuplicate, WaitModelQuota, WaitHost,
	WaitHostFull}

// waitsForAnswer is the line of a task that waits on an owner question.
const waitsForAnswer = "waits for your answer"

// Waiting is the reason one queued task waits: a kind, a short line for a row and the full text for the detail.
type Waiting struct {
	Kind WaitKind
	// Class is planned or stuck; WaitingOf fills it from Kind where the constructor did not.
	Class WaitClass
	Short string
	Text  string
	// Root is the task a chain member finally waits for; empty for the other kinds.
	Root TaskID
	// RootProject is the project of Root when it is not the waiting task's own (SCENARIOS XP-10).
	RootProject string
}

// WaitInput is what WaitingOf reads about the project of a queued task.
type WaitInput struct {
	// Open are the open tasks, by ID; Done holds the IDs of the done ones.
	Open map[TaskID]Task
	Done map[TaskID]bool
	// Hooks holds the post-merge hook outcome of the done tasks a verified after edge names.
	Hooks map[TaskID]HookOutcome
	// Foreign holds the after tasks of other projects; a done one is in Done too.
	Foreign map[TaskID]ForeignTask
	// Skips are the pile-up and hold skips of the queued tasks (see Evaluate).
	Skips map[TaskID]Skip
	// Asked holds the tasks with an open owner question.
	Asked map[TaskID]bool
	// LaneHolders are the fix-lane tasks that hold a recorded lane slot and LaneSlots is fix_lane_slots (FX-4).
	LaneHolders []TaskID
	LaneSlots   int
	// Paused is true while the project is paused; Slots of MaxParallel are used.
	Paused      bool
	Slots       int
	MaxParallel int
	// ActiveLimit is max_active_prs of the project.
	ActiveLimit int
	// Quota holds the planned quota wait of each task the scheduler holds on a short runway (SCENARIOS QD-4).
	Quota map[TaskID]string
}

// WaitingOf says why queued task t does not start, in the order the scheduler's rules apply: its predecessors, an
// open question, a paused project, the PR limits and holds (Admit, Evaluate), the fix lane, then the slots. It reports
// false when nothing holds t back, so the next tick starts it.
func WaitingOf(t Task, in WaitInput) (Waiting, bool) {
	if t.State != TaskQueued {
		return Waiting{}, false
	}
	w, ok := waitingOnChain(t, in)
	if !ok {
		w, ok = ownWaiting(t, in)
	}
	if ok && w.Class == "" {
		w.Class = w.Kind.Class()
	}
	return w, ok
}

// ownWaiting is WaitingOf without the predecessors.
func ownWaiting(t Task, in WaitInput) (Waiting, bool) {
	switch sk, skipped := in.Skips[t.ID]; {
	case t.DuplicateOf != "":
		return Waiting{Kind: WaitDuplicate, Short: "duplicate of " + string(t.DuplicateOf),
			Text: FixMatch{Task: t.DuplicateOf}.DuplicateWaiting()}, true
	case in.Asked[t.ID]:
		return Waiting{Kind: WaitOwnerQuestion, Short: waitsForAnswer, Text: waitsForAnswer}, true
	case in.Paused:
		return Waiting{Kind: WaitProjectPaused, Short: "project paused",
			Text: "project paused: resume it to start queued tasks"}, true
	case skipped:
		return skipWaiting(sk, in), true
	}
	if text, ok := in.Quota[t.ID]; ok {
		return Waiting{Kind: WaitModelQuota, Short: "waits for model quota", Text: text}, true
	}
	if id, busy := fixLaneHolder(t, in); busy {
		return Waiting{Kind: WaitFixLane, Short: "after fix task " + string(id),
			Text: laneWaitText(id, in.LaneSlots)}, true
	}
	if !t.FixLane && in.MaxParallel > 0 && in.Slots >= in.MaxParallel {
		return Waiting{Kind: WaitSlotsBusy, Short: fmt.Sprintf("all %d slots busy", in.MaxParallel),
			Text: fmt.Sprintf("all %d slots busy: starts when a worker finishes", in.MaxParallel)}, true
	}
	return Waiting{}, false
}

// laneWaitText is the waiting line of a lane task whose lane slots are all taken, first by holder.
func laneWaitText(holder TaskID, slots int) string {
	if slots <= 1 {
		return fmt.Sprintf("waits for fix task %s: the fix lane runs one at a time", holder)
	}
	return fmt.Sprintf("waits for fix task %s: all %d fix lane slots are taken", holder, slots)
}

// holderAsked names the open owner question of the task a skipped task waits behind; empty without one.
func holderAsked(holder TaskID, in WaitInput) string {
	if !in.Asked[holder] {
		return ""
	}
	return fmt.Sprintf("; %s has an open owner question, answer it to unblock", holder)
}

func skipWaiting(sk Skip, in WaitInput) Waiting {
	switch sk.Kind {
	case SkipActivePR:
		if sk.Serial {
			if w, ok := besideWaiting(sk); ok {
				return w
			}
			return Waiting{Kind: WaitActivePR, Class: sk.WaitClass(), Short: "waits on " + string(sk.Wait.Task),
				Text: fmt.Sprintf("waits on %s: serial project, one task at a time through its merge", sk.Wait.Task) +
					holderAsked(sk.Wait.Task, in)}
		}
		limit := "one open PR per project"
		if in.ActiveLimit > 1 {
			limit = fmt.Sprintf("at most %d open PRs per project", in.ActiveLimit)
		}
		return Waiting{Kind: WaitActivePR, Class: sk.WaitClass(), Short: "waits on PR " + sk.Wait.Label(),
			Text: fmt.Sprintf("waits on open PR %s: %s", sk.Wait.Label(), limit) + holderAsked(sk.Wait.Task, in)}
	case SkipHost, SkipHostFull:
		return Waiting{Kind: sk.Kind.WaitKind(), Short: sk.Detail, Text: sk.Text}
	case SkipFixLane:
		return Waiting{Kind: WaitFixLane, Short: "fix lane full", Text: sk.Detail}
	case SkipParkedCeiling:
		return Waiting{Kind: WaitParkedCeiling, Short: "parked PRs at the ceiling", Text: sk.Detail}
	}
	return Waiting{Kind: WaitHold, Short: "held", Text: sk.Detail}
}

// besideWaiting is the waiting line of a serial_parallel disjoint, lanes or optimistic refusal; false for a plain
// serial one (SCENARIOS CH-60, CH-64, CH-92).
func besideWaiting(sk Skip) (Waiting, bool) {
	on := sk.Wait.Task
	w := Waiting{Kind: WaitActivePR, Class: sk.WaitClass(), Short: "waits on " + string(on)}
	switch {
	case sk.Reserved != "":
		w.Short = "reserved by " + string(on)
		w.Text = ReservedBy(on, sk.Reserved)
	case sk.Lane != "":
		w.Short = "lane " + sk.Lane + " busy"
		w.Text = LaneBusy(on, sk.Lane)
	case sk.Unscoped:
		w.Text = fmt.Sprintf("waits on %s: serial project, a task without allowed_paths runs alone", on)
	case sk.Overlap:
		w.Short = "paths overlap " + string(on)
		w.Text = fmt.Sprintf("waits on %s: paths overlap %s, which holds the serial project", on, on)
	case sk.Optimistic:
		w.Text = fmt.Sprintf("waits on %s: serial project, %d tasks hold it, max_parallel reached", on, sk.Holders)
	case sk.Holders > 0:
		w.Text = fmt.Sprintf("waits on %s: serial project, at most %d disjoint tasks at a time through their merge",
			on, sk.Holders)
	default:
		return Waiting{}, false
	}
	return w, true
}

// waitingOnChain names the root of t's chain when a task in After is not done; the walk ends at the first task of
// another project and at a circle. A wait for a start names that task, unless the chain behind it is a circle.
func waitingOnChain(t Task, in WaitInput) (Waiting, bool) {
	holder, path := t, []TaskID{t.ID}
	var start *Waiting
	named := func(w Waiting) (Waiting, bool) {
		if start != nil {
			return *start, true
		}
		return w, true
	}
	for {
		next, ok := openAfter(holder, in)
		if !ok {
			break
		}
		if circle, ok := circleTo(path, next); ok {
			return circleWaiting(holder.ID, "", circle), true
		}
		path = append(path, next)
		f, foreign := in.Foreign[next]
		if start == nil && holder.LevelOf(next) == AfterStarted {
			w := startWaiting(next, f.Project)
			start = &w
		}
		if foreign {
			if _, circle := circleTo(path, f.WaitsFor); circle && f.State == TaskQueued {
				return foreignWaiting(next, f, path), true
			}
			return named(foreignWaiting(next, f, path))
		}
		rt, open := in.Open[next]
		if !open || rt.State != TaskQueued {
			return named(rootWaiting(holder, next, in))
		}
		holder = rt
	}
	if len(path) == 1 {
		return Waiting{}, false
	}
	return named(rootWaiting(holder, holder.ID, in))
}

// startWaiting is the wait for the start of task id; project is empty inside one project (SCENARIOS CH-95, XP-50).
func startWaiting(id TaskID, project string) Waiting {
	name := string(id)
	if project != "" {
		name += " in " + project
	}
	return Waiting{Kind: WaitPredecessor, Class: WaitPlanned, Root: id, RootProject: project,
		Short: afterShort(id, project), Text: fmt.Sprintf("after %s (waits for its start)", name)}
}

// rootWaiting says why root, the end of a chain inside one project, is not done; holder, the task
// that waits for it, is read only for a done root.
func rootWaiting(holder Task, root TaskID, in WaitInput) Waiting {
	var why string
	class := WaitPlanned
	rt, open := in.Open[root]
	switch {
	case in.Done[root]:
		why, class = verifiedWait(holder, root, in), WaitStuck
	case !open:
		why, class = "is canceled", WaitStuck
	case rt.State == TaskQueued:
		if w, ok := ownWaiting(rt, in); ok {
			why, class = w.Text, cmp.Or(w.Class, w.Kind.Class())
		} else {
			why = "is queued"
		}
	default:
		why = stateWord(rt.State)
		if !driven(rt) {
			class = WaitStuck
		}
	}
	return Waiting{Kind: WaitPredecessor, Class: class, Root: root, Short: "after " + string(root),
		Text: fmt.Sprintf("waits for %s, which %s", root, why)}
}

// openAfter returns the first task in t.After that is not done.
func openAfter(t Task, in WaitInput) (TaskID, bool) {
	i := slices.IndexFunc(t.After, func(id TaskID) bool { return !in.Done[id] || verifiedWait(t, id, in) != "" })
	if i < 0 {
		return "", false
	}
	return t.After[i], true
}

func stateWord(s TaskState) string {
	switch s {
	case TaskRunning:
		return "is running"
	case TaskGating:
		return "is in the gate"
	case TaskPostMerge:
		return "is merging"
	case TaskNeedsOwner:
		return waitsForAnswer
	case TaskPaused:
		return "is paused"
	case TaskFailed:
		return "failed"
	}
	return "is " + string(s)
}

// fixLaneHolder is the first recorded lane holder that keeps fix task t waiting once the holders fill fix_lane_slots
// (CH-8, FX-4).
func fixLaneHolder(t Task, in WaitInput) (TaskID, bool) {
	if !t.FixLane || slices.Contains(in.LaneHolders, t.ID) {
		return "", false
	}
	var ids []TaskID
	for _, id := range in.LaneHolders {
		if o, ok := in.Open[id]; ok && o.Project == t.Project {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) < max(in.LaneSlots, 1) {
		return "", false
	}
	return slices.Min(ids), true
}

// WhyNothingStarts is the one line of a project whose ready tasks all wait while no worker runs; empty when a worker
// runs, no task is ready or a ready task has no reason (it starts on the next tick). ready holds the reason of each
// ready task.
func WhyNothingStarts(ready []Waiting, worker bool) string {
	if worker || len(ready) == 0 {
		return ""
	}
	noun := "tasks wait"
	if len(ready) == 1 {
		noun = "task waits"
	}
	return fmt.Sprintf("%d ready %s, none starts: %s", len(ready), noun,
		strings.TrimPrefix(ready[0].Text, "waits: "))
}
