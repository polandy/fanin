package model

// LeaseKind names the background activity of a task that a store lease covers (see SCENARIOS WD-9).
type LeaseKind string

// The lease kinds.
const (
	// LeaseGate covers one gate read of a gating task.
	LeaseGate LeaseKind = "gate_read"
	// LeaseReview covers fanin's review run of one PR head.
	LeaseReview LeaseKind = "review"
	// LeaseVerify covers fanin's verify run of one PR head.
	LeaseVerify LeaseKind = "verify"
	// LeasePreGo covers the pre-go check of a ready PR.
	LeasePreGo LeaseKind = "pre_go"
	// LeasePick covers the picker run of a queued task.
	LeasePick LeaseKind = "pick"
	// LeasePlan covers the plan run of a plan task.
	LeasePlan LeaseKind = "plan"
	// LeaseMerge covers one merge attempt, its post-merge hook included.
	LeaseMerge LeaseKind = "merge"
	// LeaseTriage covers one triage run of a failed run (SCENARIOS TR-1).
	LeaseTriage LeaseKind = "triage"
)

// AllLeaseKinds lists every LeaseKind.
var AllLeaseKinds = []LeaseKind{LeaseGate, LeaseReview, LeaseVerify, LeasePreGo, LeasePick, LeasePlan, LeaseMerge, LeaseTriage}

// ParseLeaseKind reads a stored lease kind; an unknown value is ErrUnknownValue.
func ParseLeaseKind(s string) (LeaseKind, error) { return parse("lease kind", s, AllLeaseKinds) }

// GoesOnInDrain reports whether a drain without a stop still starts work of kind: a gate read and a merge are short
// and a restart cannot leave them half-done (SCENARIOS RP-41).
func (k LeaseKind) GoesOnInDrain() bool { return k == LeaseGate || k == LeaseMerge }
