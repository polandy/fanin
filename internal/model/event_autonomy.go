package model

// EventAutonomySet records a change of the autonomy settings by the owner; the detail is "<scope>: <what changed>",
// and a project's change carries that project (SCENARIOS AU-23).
const EventAutonomySet EventType = "autonomy_set"

func init() {
	AllEventTypes = append(AllEventTypes, EventAutonomySet)
	EventClasses[EventAutonomySet] = EventClassState
}

// OwnerScopeGlobal is the owner setting scope of every project; no project may carry the name.
const OwnerScopeGlobal = "global"

// EventAutoAnswerRejected records that the one-time take-over of auto_answer took nothing because a project's value
// is neither true nor false; it carries that project (SCENARIOS AU-22).
const EventAutoAnswerRejected EventType = "auto_answer_rejected"

func init() {
	AllEventTypes = append(AllEventTypes, EventAutoAnswerRejected)
	EventClasses[EventAutoAnswerRejected] = EventClassState
}
