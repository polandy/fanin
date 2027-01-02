package model

// The event types of the load keeper of a host, retired with it: fanind no longer reads a host's load, so nothing
// writes these. They stay in AllEventTypes and EventClasses because store.eventrow parses the type of every stored
// row, and a store that holds rows of an older fanind must read. A name here is forever: dropping one breaks such a
// store, so a retired event is never renamed either.

const (
	// EventHostLoad is the retired load verdict of a host; was and state were in its attrs.
	EventHostLoad EventType = "host_load"
	// EventHostIdle is the retired record of a host that had places while work waited.
	EventHostIdle EventType = "host_idle"
)

// AllRetiredEventTypes are the event types nothing writes any more; every one of them is in AllEventTypes.
var AllRetiredEventTypes = []EventType{EventHostLoad, EventHostIdle}

// The attrs keys of the two rows a store of an older fanind still holds. Nothing writes these events any more and a
// read must not judge old values, so every key takes any non-empty text.
const (
	attrLoadWas       = "load_was"
	attrLoadState     = "load_state"
	attrMeasure       = "measure"
	attrValue         = "value"
	attrHostIdleState = "host_idle_state"
	attrFree          = "free"
	attrWaiting       = "waiting"
	attrTask          = "task"
	attrSince         = "since"
)

func init() {
	AllEventTypes = append(AllEventTypes, AllRetiredEventTypes...)
	for _, t := range AllRetiredEventTypes {
		EventClasses[t] = EventClassState
	}
	attrSchema[EventHostLoad] = map[string]attrSpec{AttrHost: {}, attrLoadWas: {}, attrLoadState: {},
		attrMeasure: {}, attrValue: {}, AttrLimit: {}}
	attrSchema[EventHostIdle] = map[string]attrSpec{AttrHost: {}, attrHostIdleState: {}, attrFree: {},
		attrWaiting: {}, AttrKind: {}, attrTask: {}, attrSince: {}}
}
