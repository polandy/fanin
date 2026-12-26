package model

import (
	"fmt"
	"slices"
	"strings"
)

// ReasonClass says who clears a skip reason (SCENARIOS WD-14).
type ReasonClass string

// The reason classes.
const (
	// ReasonSelf is a reason that an event inside fanin clears: a merge, a CI result, a timer or a lifted hold.
	ReasonSelf ReasonClass = "self"
	// ReasonOwner is a reason only the owner clears.
	ReasonOwner ReasonClass = "owner"
)

// SkipKind names why the dispatcher leaves a ready task alone.
type SkipKind string

// The skip kinds.
const (
	SkipActivePR      SkipKind = "active_pr"
	SkipParkedCeiling SkipKind = "parked_ceiling"
	SkipHold          SkipKind = "hold"
	SkipFixLane       SkipKind = "fix_lane"
	// SkipHost is a task whose worker host is not up (SCENARIOS RH-31).
	SkipHost SkipKind = "host"
	// SkipHostFull is a task that no host of its project takes, though not only because one is down (SCENARIOS LD-17).
	SkipHostFull SkipKind = "host_full"
)

// HostWait is why no host takes the start of a ready task.
type HostWait struct {
	// NotUp is set when a host that is not up is a cause.
	NotUp bool
	// Short joins the reason of each host; Text is the wait of the task as a sentence body.
	Short, Text string
}

// HostSkip is the skip of task by w; fanind asks the hosts again by itself.
func HostSkip(task TaskID, w HostWait) Skip {
	sk := Skip{Task: task, Kind: SkipHostFull, Class: ReasonSelf, Event: "a host takes the task", Live: true,
		Detail: w.Short, Text: w.Text,
		Action: "change what the reason names on a host of the project, or cancel " + string(task)}
	if w.NotUp {
		sk.Kind, sk.Event = SkipHost, "the host is up"
		sk.Action = "check the host's ssh access, tunnel and fanin version; fanind probes it again by itself"
	}
	return sk
}

// Skip is why one ready task is not started: its class, the event that clears it and whether something drives it.
type Skip struct {
	Task  TaskID
	Kind  SkipKind
	Class ReasonClass
	// Event names what clears the reason, for example "merge of PR #7 of a1" or "hold h1 lifted".
	Event string
	// Live is true when something drives Event: an active task, a running fix task, an armed timer, or, for an owner
	// reason, an open owner question.
	Live bool
	// Detail is the reason line for the board and the log.
	Detail string
	// Text is the waiting line of a host skip.
	Text string
	// Action is what the owner can do about it.
	Action string
	// Wait is the active PR a SkipActivePR waits behind.
	Wait OpenPR
	// Serial is true when Wait holds a serial project, whatever its class (SCENARIOS CH-58).
	Serial bool
	// Overlap, Unscoped and Holders carry the serial_parallel disjoint refusal of Admission (SCENARIOS CH-60);
	// Optimistic marks Holders as the optimistic one (SCENARIOS CH-92).
	Overlap, Unscoped bool
	Holders           int
	Optimistic        bool
	// Lane is the busy lane of a serial_parallel lanes refusal (SCENARIOS CH-64).
	Lane string
	// Reserved is the file of Wait's reservation the task waits behind (SCENARIOS CH-112).
	Reserved string
}

// LivenessInput is what Liveness reads about one project right after dispatch.
type LivenessInput struct {
	// Ready are the project's ready tasks.
	Ready []Task
	// Busy counts the live runs and pickers that work.
	Busy int
	Open []OpenPR
	// Limits are the project's PR limits.
	Limits Limits
	// FixLane are the fix-lane task IDs.
	FixLane map[TaskID]bool
	// LaneHolders are the fix-lane tasks that hold a lane slot and LaneSlots is fix_lane_slots; both unset skips the lane.
	LaneHolders []TaskID
	LaneSlots   int
	Holds       []Hold
	// Tasks are all tasks of the project, to tell whether a fix task runs.
	Tasks []Task
	// CITimers holds the fix task IDs of the ci holds whose re-read timer is armed.
	CITimers map[TaskID]bool
	// Asked is true when the project has an open owner question that is not a stalled-loop question.
	Asked bool
	// NoSlot is true when no physical slot is left for a lane task: max_parallel, the lane slots and the hold-fix slot are taken.
	NoSlot bool
	// FixDepth is how many running lane tasks a lane task fixes in a chain: 1 is a fix of a running lane task, more is refused.
	FixDepth map[TaskID]int
	// LaneUnreadable is true when the store could not say whether the lane is free.
	LaneUnreadable bool
	// HostWaits is why no host takes a ready task, for each such task (SCENARIOS RH-31, LD-14, LD-17).
	HostWaits map[TaskID]HostWait
}

// FixBlockReason names why a ready fix-lane task that has a lane slot still cannot start.
type FixBlockReason string

// The fix block reasons.
const (
	FixBlockStopHold        FixBlockReason = "stop_hold"
	FixBlockNoSlot          FixBlockReason = "no_slot"
	FixBlockStoreUnreadable FixBlockReason = "store_unreadable"
	FixBlockDepth           FixBlockReason = "depth"
)

// MaxFixDepth is how many fix levels a running lane task admits past the lane limit: its fix, not the fix of that fix.
const MaxFixDepth = 1

// AllFixBlockReasons lists every FixBlockReason.
var AllFixBlockReasons = []FixBlockReason{FixBlockStopHold, FixBlockNoSlot, FixBlockStoreUnreadable, FixBlockDepth}

// FixSource is who queued a fix-lane task.
type FixSource string

// The fix sources.
const (
	FixSourceCI       FixSource = "ci"
	FixSourceOwner    FixSource = "owner"
	FixSourceExpedite FixSource = "expedite"
)

// AllFixSources lists every FixSource.
var AllFixSources = []FixSource{FixSourceCI, FixSourceOwner, FixSourceExpedite}

// FixBlock is a ready lane task that has a lane slot and still cannot start, with the command that clears the cause.
type FixBlock struct {
	Task   TaskID
	Reason FixBlockReason
	Action string
}

// Liveness is the verdict of the liveness invariant for one project.
type Liveness struct {
	Skips []Skip
	// Startable is true when a ready task has no skip reason: the next step starts it.
	Startable bool
	// Deadlock is true when ready tasks wait, nothing works, and no reason is live.
	Deadlock bool
	// FixBlocked are the ready lane tasks that cannot start although the lane has room; each is a deadlock at once.
	FixBlocked []FixBlock
}

// Evaluate checks the invariant: for a project the owner has not stopped, a ready task means a worker or picker
// runs, or a live reason holds it (SCENARIOS WD-14). It reads nothing but its input.
func Evaluate(in LivenessInput) Liveness {
	var v Liveness
	for _, t := range in.Ready {
		sk, skipped := skipOf(in, t)
		if !skipped {
			v.Startable = true
			continue
		}
		v.Skips = append(v.Skips, sk)
	}
	v.FixBlocked = fixBlocks(in)
	if len(in.Ready) == 0 || in.Busy > 0 || v.Startable {
		return v
	}
	v.Deadlock = !slices.ContainsFunc(v.Skips, func(s Skip) bool { return s.Live })
	return v
}

func skipOf(in LivenessInput, t Task) (Skip, bool) {
	if w, ok := in.HostWaits[t.ID]; ok {
		return HostSkip(t.ID, w), true
	}
	switch adm := Admit(t, in.Open, in.Limits, in.FixLane[t.ID]); {
	case adm.Ceiling:
		return ceilingSkip(in, t, adm), true
	case !adm.Admit:
		o := adm.Wait
		class, live := ReasonSelf, o.Class == ClassActive && !deadRed(in, o)
		if adm.Serial && (o.Class != ClassActive || adm.Reserved != "") {
			class, live = ReasonOwner, in.Asked || stopped(in, o.Task)
		}
		return Skip{Task: t.ID, Kind: SkipActivePR, Class: class, Event: "merge of PR " + o.Label(),
			Live: live, Detail: adm.Reason(), Wait: o, Serial: adm.Serial, Overlap: adm.Overlap, Unscoped: adm.Unscoped,
			Holders: adm.Holders, Optimistic: adm.Optimistic, Lane: adm.Lane, Reserved: adm.Reserved,
			Action: fmt.Sprintf("merge or close PR %s, or cancel %s", o.Label(), o.Task)}, true
	}
	if in.FixDepth[t.ID] > MaxFixDepth {
		return depthSkip(t), true
	}
	if sk, ok := laneSkip(in, t); ok {
		return sk, true
	}
	for _, h := range in.Holds {
		if h.Kind == HoldStop || h.Kind == HoldCI && h.FixTask != t.ID {
			return holdSkip(in, t, h), true
		}
	}
	return Skip{}, false
}

// laneSkip says why fix-lane task t waits for a lane slot; the fix task of an active ci hold never does.
func laneSkip(in LivenessInput, t Task) (Skip, bool) {
	if !in.FixLane[t.ID] || in.LaneSlots <= 0 || in.FixDepth[t.ID] > 0 ||
		slices.ContainsFunc(in.Holds, func(h Hold) bool { return h.Kind == HoldCI && h.FixTask == t.ID }) {
		return Skip{}, false
	}
	holders := slices.DeleteFunc(slices.Clone(in.LaneHolders), func(id TaskID) bool { return id == t.ID })
	if len(holders) < in.LaneSlots {
		return Skip{}, false
	}
	names := make([]string, len(holders))
	for i, id := range holders {
		names[i] = string(id)
	}
	return Skip{Task: t.ID, Kind: SkipFixLane, Class: ReasonSelf, Event: "a fix lane slot frees", Live: true,
		Detail: "waits (fix lane full: " + strings.Join(names, ", ") + ")",
		Action: "wait for " + strings.Join(names, ", ") + ", or cancel one"}, true
}

// depthSkip says why a fix of a fix of a running lane task is refused; only the owner can clear it.
func depthSkip(t Task) Skip {
	return Skip{Task: t.ID, Kind: SkipFixLane, Class: ReasonOwner, Event: "the owner decides",
		Detail: "refused (fix of a fix of a running lane task)", Action: depthAction}
}

const depthAction = "cancel this task, or fix its target in an owner session"

func holdSkip(in LivenessInput, t Task, h Hold) Skip {
	sk := Skip{Task: t.ID, Kind: SkipHold, Class: ReasonOwner, Event: "hold " + h.ID + " lifted",
		Detail: fmt.Sprintf("held (%s %s): %s", h.Kind, h.ID, h.Reason),
		Action: fmt.Sprintf("fix the cause of hold %s and run fanin hold lift", h.ID)}
	if h.Kind == HoldCI {
		sk.Class = ReasonSelf
		sk.Live = in.CITimers[h.FixTask] || fixDriven(in, h.FixTask)
		return sk
	}
	sk.Live = in.Asked
	return sk
}

// fixDriven is true when the fix task has started and does not wait on the owner.
func fixDriven(in LivenessInput, id TaskID) bool {
	return slices.ContainsFunc(in.Tasks, func(t Task) bool { return t.ID == id && driven(t) })
}

// driven is true for a task that progresses by itself: started, not queued and not parked.
func driven(t Task) bool {
	switch t.State {
	case TaskRunning, TaskGating, TaskPostMerge:
		return true
	}
	return false
}

// ceilingSkip says why t waits at the parked ceiling; only PRs the owner unparks hold it, so it is live once asked
// (SCENARIOS CH-38).
func ceilingSkip(in LivenessInput, t Task, adm Admission) Skip {
	events := make([]string, len(adm.Parked))
	for i, o := range adm.Parked {
		events[i] = fmt.Sprintf("unpark of PR %s (%s)", o.Label(), o.Unpark)
	}
	return Skip{Task: t.ID, Kind: SkipParkedCeiling, Class: ReasonOwner, Detail: adm.Reason(), Live: in.Asked,
		Event: strings.Join(events, ", "), Action: "resolve a parked PR: fix what it waits on, or cancel its task"}
}

// stopped is true for a stopped task, which owes its own stuck question (SCENARIOS OA-51, WD-32).
func stopped(in LivenessInput, id TaskID) bool {
	return slices.ContainsFunc(in.Tasks, func(t Task) bool {
		return t.ID == id && (t.State == TaskPaused || t.State == TaskNeedsOwner || t.State == TaskFailed)
	})
}

// deadRed is true for an active PR with a red gate that no run and no fix drives: nothing will change it.
func deadRed(in LivenessInput, o OpenPR) bool {
	return o.RedGate && !o.Running && !slices.ContainsFunc(in.Tasks, func(t Task) bool { return t.FixLane && driven(t) })
}

// fixBlocks lists the ready lane tasks that a stop hold, a missing physical slot or an unreadable store keep from
// starting although the lane has a free slot. A task that waits for a lane slot is not one (SCENARIOS CH-19).
func fixBlocks(in LivenessInput) []FixBlock {
	var out []FixBlock
	for _, t := range in.Ready {
		if !in.FixLane[t.ID] || in.LaneSlots <= 0 {
			continue
		}
		if in.FixDepth[t.ID] > MaxFixDepth {
			out = append(out, FixBlock{Task: t.ID, Reason: FixBlockDepth, Action: depthAction})
			continue
		}
		if _, full := laneSkip(in, t); full {
			continue
		}
		fixHolds := slices.ContainsFunc(in.Holds, func(h Hold) bool { return h.Kind == HoldCI && h.FixTask == t.ID })
		var b FixBlock
		switch {
		case in.LaneUnreadable:
			b = FixBlock{Reason: FixBlockStoreUnreadable, Action: "fix the store (see the fanind log); the lane starts again by itself"}
		case slices.ContainsFunc(in.Holds, func(h Hold) bool { return h.Kind == HoldStop }):
			i := slices.IndexFunc(in.Holds, func(h Hold) bool { return h.Kind == HoldStop })
			b = FixBlock{Reason: FixBlockStopHold,
				Action: fmt.Sprintf("fix the cause of hold %s and run fanin hold lift", in.Holds[i].ID)}
		case in.NoSlot && !fixHolds:
			b = FixBlock{Reason: FixBlockNoSlot, Action: "cancel or finish a running task to free a slot, or raise max_parallel"}
		default:
			continue
		}
		b.Task = t.ID
		out = append(out, b)
	}
	return out
}
