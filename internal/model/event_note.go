package model

// EventOwnerNote records the owner's note for the task's next run; the detail is the note text, the next run's
// prompt carries it once (SCENARIOS OA-100).
const EventOwnerNote EventType = "owner_note"

func init() {
	AllEventTypes = append(AllEventTypes, EventOwnerNote)
	EventClasses[EventOwnerNote] = EventClassState
}
