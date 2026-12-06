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
)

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
	// Action is what the owner can do about it.
	Action string
	// Wait is the active PR a SkipActivePR waits behind.
	Wait OpenPR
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
}

// Liveness is the verdict of the liveness invariant for one project.
type Liveness struct {
	Skips []Skip
	// Startable is true when a ready task has no skip reason: the next step starts it.
	Startable bool
	// Deadlock is true when ready tasks wait, nothing works, and no reason is live.
	Deadlock bool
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
	if len(in.Ready) == 0 || in.Busy > 0 || v.Startable {
		return v
	}
	v.Deadlock = !slices.ContainsFunc(v.Skips, func(s Skip) bool { return s.Live })
	return v
}

func skipOf(in LivenessInput, t Task) (Skip, bool) {
	switch adm := Admit(t, in.Open, in.Limits, in.FixLane[t.ID]); {
	case adm.Ceiling:
		return ceilingSkip(in, t, adm), true
	case !adm.Admit:
		o := adm.Wait
		return Skip{Task: t.ID, Kind: SkipActivePR, Class: ReasonSelf, Event: "merge of PR " + o.Label(),
			Live: o.Class == ClassActive, Detail: adm.Reason(), Wait: o,
			Action: fmt.Sprintf("merge or close PR %s, or cancel %s", o.Label(), o.Task)}, true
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
	if !in.FixLane[t.ID] || in.LaneSlots <= 0 ||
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

func ceilingSkip(in LivenessInput, t Task, adm Admission) Skip {
	sk := Skip{Task: t.ID, Kind: SkipParkedCeiling, Class: ReasonOwner, Detail: adm.Reason(),
		Action: "resolve a parked PR: fix what it waits on, or cancel its task"}
	var events []string
	var selfLive, ownerLive, selfDead bool
	for _, o := range in.Open {
		if o.Class != ClassParked {
			continue
		}
		events = append(events, fmt.Sprintf("unpark of PR %s (%s)", o.Label(), o.Unpark))
		class, live := unparkLive(in, o)
		selfLive = selfLive || live && class == ReasonSelf
		ownerLive = ownerLive || live && class == ReasonOwner
		selfDead = selfDead || !live && class == ReasonSelf
	}
	switch {
	case selfLive:
		sk.Class, sk.Live = ReasonSelf, true
	case ownerLive:
		sk.Live = true
	case selfDead:
		sk.Class = ReasonSelf
	}
	sk.Event = strings.Join(events, ", ")
	return sk
}

// unparkLive says who unparks the parked PR o and whether that is driven now.
func unparkLive(in LivenessInput, o OpenPR) (ReasonClass, bool) {
	switch o.Unpark {
	case UnparkHold:
		for _, h := range in.Holds {
			if h.Kind == HoldCI {
				return ReasonSelf, in.CITimers[h.FixTask] || fixDriven(in, h.FixTask)
			}
		}
		return ReasonOwner, in.Asked
	case UnparkFix:
		return ReasonSelf, slices.ContainsFunc(in.Tasks, func(t Task) bool { return t.FixLane && driven(t) }) ||
			slices.ContainsFunc(in.Holds, func(h Hold) bool { return h.Kind == HoldCI && fixDriven(in, h.FixTask) })
	case UnparkCatchUp:
		return ReasonSelf, slices.ContainsFunc(in.Open, func(p OpenPR) bool { return p.Class == ClassActive })
	}
	return ReasonOwner, in.Asked
}
