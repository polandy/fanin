package deploy

import "github.com/polandy/fanin/internal/model"

// Phases are what is in flight that a restart would cut off or redo, read from a snapshot or from the store.
type Phases struct {
	Leases    []Lease
	Verifying []string // the runs with a verify in flight
	PostMerge []string // the tasks in post-merge
	Locks     []Lock   // the live project locks; a stale one is left out
	Starting  []Run    // the runs whose spawn is in flight
	// Undeployed are the live runs of merged tasks whose fix is not deployed yet (SCENARIOS DP-16).
	Undeployed []Run
	// Gating are the gating tasks, whose gates a drain still reads (SCENARIOS DP-7).
	Gating []string
}

// Lease is a daemon-owned activity of a task.
type Lease struct {
	Kind   model.LeaseKind
	TaskID string
}

// Lock is a held project lock: a merge is in flight.
type Lock struct{ Project, Holder string }

// Run is a run of a task.
type Run struct{ ID, TaskID string }

// Blocker is one phase in flight, its wait class and the text `fanin deploy ready` prints for it.
type Blocker struct {
	Wait model.DeployWait
	Text string
}

// HoldsTrigger reports whether b holds the self-deploy trigger back: a merge or a post-merge step in flight. The
// deploy's drain waits for the other phases (SCENARIOS DP-9).
func (b Blocker) HoldsTrigger() bool {
	return b.Wait == model.WaitMerge || b.Wait == model.WaitPostMerge
}

// leaseLabels names each lease kind in a blocker (SCENARIOS DP-6).
var leaseLabels = map[model.LeaseKind]string{
	model.LeaseGate: "gate read", model.LeaseReview: "review", model.LeaseVerify: "verify run",
	model.LeasePreGo: "pre-go check",
	model.LeasePick:  "picker", model.LeasePlan: "plan", model.LeaseMerge: "post-merge hook",
}

// Blockers names every phase of p that is not restart-safe (SCENARIOS DP-3, DP-5, DP-6, DP-16): the activities in
// flight, the tasks in post-merge, the live project locks, the runs whose spawn is in flight and the live runs of
// merged, undeployed tasks, in that order.
func Blockers(p Phases) []Blocker {
	out := InFlight(p)
	for _, t := range p.PostMerge {
		out = append(out, Blocker{model.WaitPostMerge, "task " + t + " is in post-merge"})
	}
	for _, l := range p.Locks {
		out = append(out, Blocker{model.WaitMerge, "project " + l.Project + " is locked by " + l.Holder})
	}
	for _, r := range p.Starting {
		out = append(out, Blocker{model.WaitSpawn, startingText(r)})
	}
	for _, r := range p.Undeployed {
		out = append(out, Blocker{model.WaitActivity,
			"run " + r.ID + " of merged task " + r.TaskID + " is still live; its fix is not deployed"})
	}
	return out
}

// InFlight names the daemon-owned activities of p, one blocker each: the leased ones and the verify runs.
func InFlight(p Phases) []Blocker {
	var out []Blocker
	for _, l := range p.Leases {
		out = append(out, Blocker{model.WaitActivity, leaseText(l)})
	}
	for _, run := range p.Verifying {
		out = append(out, Blocker{model.WaitActivity, verifyText(run)})
	}
	return out
}

// Texts returns the text of each blocker; none is nil.
func Texts(bs []Blocker) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Text)
	}
	return out
}

// Drain splits what `fanin drain` names (SCENARIOS DP-7): waits are the activities and worker spawns the drain waits
// for, goesOn the gate reads and merges in flight and the gating tasks, whose gates a drain keeps reading.
func Drain(p Phases) (waits, goesOn []string) {
	for _, l := range p.Leases {
		text := leaseText(l)
		if l.Kind.GoesOnInDrain() {
			goesOn = append(goesOn, text)
		} else {
			waits = append(waits, text)
		}
	}
	for _, run := range p.Verifying {
		waits = append(waits, verifyText(run))
	}
	for _, r := range p.Starting {
		waits = append(waits, startingText(r))
	}
	for _, t := range p.Gating {
		goesOn = append(goesOn, "task "+t+" is gating; its gate is read")
	}
	return waits, goesOn
}

// leaseText names the activity of lease l in flight.
func leaseText(l Lease) string {
	label, ok := leaseLabels[l.Kind]
	if !ok {
		label = string(l.Kind)
	}
	return label + " of task " + l.TaskID + " is in flight"
}

// verifyText names the verify run of run in flight.
func verifyText(run string) string { return "verify of run " + run + " is in flight" }

// startingText names the spawn of r in flight.
func startingText(r Run) string { return "run " + r.ID + " of task " + r.TaskID + " is starting" }
