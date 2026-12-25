package model

// EventVerifyHoldStarted records that a drain began to hold new verify runs and pushes, so it has no project; a
// drain_started or drain_ended ends the hold (SCENARIOS WD-39).
const EventVerifyHoldStarted EventType = "verify_hold_started"

func init() {
	AllEventTypes = append(AllEventTypes, EventVerifyHoldStarted)
	EventClasses[EventVerifyHoldStarted] = EventClassState
}
