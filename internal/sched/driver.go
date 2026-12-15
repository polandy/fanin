package sched

import "github.com/polandy/fanin/internal/model"

// driverInput is what driverOf reads of one open task.
type driverInput struct {
	state                              model.TaskState
	run                                model.Run
	timers                             int
	asked, leased, repairing, paneGone bool
	mergeHeld, ready, afterOpen        bool
}

// driverOf names what drives a task; empty when nothing does (SCENARIOS WD-29).
func driverOf(in driverInput) model.DriverKind { return "" }
