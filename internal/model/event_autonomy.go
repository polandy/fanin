package model

// EventAutonomySet records a change of the autonomy settings by the owner; the detail is "<scope>: <what changed>",
// and a project's change carries that project (SCENARIOS AU-23).
const EventAutonomySet EventType = "autonomy_set"

func init() {
	AllEventTypes = append(AllEventTypes, EventAutonomySet)
	EventClasses[EventAutonomySet] = EventClassState
}
