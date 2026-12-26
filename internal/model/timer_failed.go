package model

// The attrs of a timer_failed event (SCENARIOS WD-41).
const (
	// AttrTimer is the kind of the timer.
	AttrTimer = "timer"
	// AttrTimerID is the timer's id, which it keeps while it is tried again.
	AttrTimerID = "timer_id"
)

func init() {
	attrSchema[EventTimerFailed] = map[string]attrSpec{AttrTimer: {}, AttrTimerID: {}}
}
