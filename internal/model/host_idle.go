package model

import (
	"slices"
	"strings"
)

// EventHostIdle records that a worker host has had free places while work waits there, when its cause changes and when
// it ends; its attrs carry host, host_idle_state, free, waiting, kind, task and since (SCENARIOS LD-22, LD-27).
const EventHostIdle EventType = "host_idle"

// HostIdleState is what a host_idle event says of its host.
type HostIdleState string

// The host idle states.
const (
	HostIdle HostIdleState = "idle"
	HostBusy HostIdleState = "busy"
)

// AllHostIdleStates lists every HostIdleState.
var AllHostIdleStates = []HostIdleState{HostIdle, HostBusy}

// WaitReady is the kind of a queued task without a published wait: nothing holds it, it has not started (LD-28).
const WaitReady WaitKind = "ready"

// The attrs of a host_idle.
const (
	AttrHostIdleState = "host_idle_state"
	// AttrFree counts the free places, AttrWaiting the queued tasks that may run on the host.
	AttrFree    = "free"
	AttrWaiting = "waiting"
	// AttrIdleTask is the root task of the winning wait, absent without one; AttrIdleSince when free places and waiting
	// work began, RFC 3339.
	AttrIdleTask  = "task"
	AttrIdleSince = "since"
)

func init() {
	AllEventTypes = append(AllEventTypes, EventHostIdle)
	EventClasses[EventHostIdle] = EventClassState
	attrSchema[EventHostIdle] = map[string]attrSpec{AttrHost: {}, AttrHostIdleState: valueSet(AllHostIdleStates),
		AttrFree: countSpec, AttrWaiting: countSpec,
		AttrKind: valueSet(append(slices.Clone(AllWaitKinds), WaitReady)), AttrIdleTask: {}, AttrIdleSince: {}}
}

// RootClause is what the root of w does, in the words of w's own text: "is running" of "waits for t-1, which is
// running". For a wait on a task of another project it is the part after the colon; false without such a part.
func (w Waiting) RootClause() (string, bool) {
	if w.Root == "" {
		return "", false
	}
	if rest, ok := strings.CutPrefix(w.Text, "waits for "+string(w.Root)+", which "); ok {
		return rest, true
	}
	if w.RootProject != "" {
		return strings.CutPrefix(w.Text, "waits for "+string(w.Root)+" in "+w.RootProject+": ")
	}
	return "", false
}
