package model

func init() {
	AllEventTypes = append(AllEventTypes, EventVerifyHoldStarted)
	EventClasses[EventVerifyHoldStarted] = EventClassState
}
