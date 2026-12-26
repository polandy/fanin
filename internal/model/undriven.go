package model

// EventUndriven records an open task the reconciliation pass found without a driver on two passes in a row; its
// attrs name the repair the owner may confirm and the task and run state it was seen in (SCENARIOS WD-30).
const EventUndriven EventType = "undriven"

// EventDriven ends an undriven episode: the task has a driver again, or the owner ran its repair (SCENARIOS WD-30).
const EventDriven EventType = "driven"

// DriverKind names what moves an open task on (SCENARIOS WD-30).
type DriverKind string

// The driver kinds, in the order the reconciliation pass looks for them.
const (
	// DriverQuestion is an open owner question of the task.
	DriverQuestion DriverKind = "question"
	// DriverOwner is a task the owner holds by its state: needs_owner, paused or failed.
	DriverOwner DriverKind = "owner"
	// DriverLease is background work in flight: a store lease, a gate turn, a PR read, a picker or a pending retry.
	DriverLease DriverKind = "lease"
	// DriverRun is a live run that is starting, working or stalled, its pane not gone.
	DriverRun DriverKind = "run"
	// DriverTimer is an armed timer that moves the task, or a reconcile repair waiting out its backoff.
	DriverTimer DriverKind = "timer"
	// DriverHold is a hold that stops the task's merge; lifting it moves the task on.
	DriverHold DriverKind = "hold"
	// DriverGo is a green, ready PR that waits for the owner's go.
	DriverGo DriverKind = "go"
	// DriverDependency is a queued task waiting on an open after task.
	DriverDependency DriverKind = "dependency"
	// DriverQueue is a queued task the next start pass takes when a slot frees.
	DriverQueue DriverKind = "queue"
	// DriverBacklog is a task parked in the backlog until the owner promotes it or its milestone starts.
	DriverBacklog DriverKind = "backlog"
	// DriverVerify is a fanin_verify of the reported run in flight.
	DriverVerify DriverKind = "verify"
	// DriverDrain is a next step that waits only for the drain to end.
	DriverDrain DriverKind = "drain"
	// DriverRepair is the owner's repair of an undriven task; only a driven event carries it.
	DriverRepair DriverKind = "repair"
)

// AllDriverKinds lists every DriverKind.
var AllDriverKinds = []DriverKind{DriverQuestion, DriverOwner, DriverLease, DriverRun, DriverTimer, DriverHold, DriverGo,
	DriverDependency, DriverQueue, DriverBacklog, DriverVerify,
	DriverDrain, DriverRepair}

// UndrivenRepair is the owner-confirmed action that gives an undriven task its driver back (SCENARIOS WD-30).
type UndrivenRepair string

// The repairs of an undriven task.
const (
	// RepairTakeReport adopts the late done_pr of the task's reported run and starts the gate.
	RepairTakeReport UndrivenRepair = "take_report"
	// RepairRetryGate gates the done_pr the task's reported run holds again.
	RepairRetryGate UndrivenRepair = "retry_gate"
	// RepairResume ends the task's open run and queues the task for a fresh one.
	RepairResume UndrivenRepair = "resume"
)

// AllUndrivenRepairs lists every UndrivenRepair.
var AllUndrivenRepairs = []UndrivenRepair{RepairTakeReport, RepairRetryGate, RepairResume}

// The attrs of the undriven and driven events.
const (
	// AttrRepair is the UndrivenRepair an undriven event names.
	AttrRepair = "repair"
	// AttrTaskState is the task's state when the pass flagged it.
	AttrTaskState = "task_state"
	// AttrDriver is the DriverKind a driven event names.
	AttrDriver = "driver"
)

// UndrivenOpen reports whether the newest undriven event u is newer than the newest driven event d of the same task,
// so the episode is open; ok and dok say whether each was found.
func UndrivenOpen(u Event, ok bool, d Event, dok bool) bool {
	return ok && (!dok || u.Seq > d.Seq)
}

func init() {
	attrSchema[EventUndriven] = map[string]attrSpec{AttrRepair: valueSet(AllUndrivenRepairs),
		AttrTaskState: valueSet(AllTaskStates), AttrRunState: valueSet(AllRunStates)}
	attrSchema[EventDriven] = map[string]attrSpec{AttrDriver: valueSet(AllDriverKinds)}
}
