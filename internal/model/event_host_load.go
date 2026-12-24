package model

// DetailWouldHold is the detail of a host_load whose start went ahead only because no hold is in force (SCENARIOS LD-9).
const DetailWouldHold = "would_hold"

// The attrs of a host_load.
const (
	// AttrLoadWas is the HostLoadState before, AttrLoadState the one now.
	AttrLoadWas   = "load_was"
	AttrLoadState = "load_state"
	// AttrMeasure is the HostMeasure that decided, AttrValue and AttrLimit its decimal numbers in the measure's unit.
	AttrMeasure = "measure"
	AttrValue   = "value"
	AttrLimit   = "limit"
)

func init() {
	attrSchema[EventHostLoad] = map[string]attrSpec{AttrHost: {}, AttrLoadWas: valueSet(AllHostLoadStates),
		AttrLoadState: valueSet(AllHostLoadStates), AttrMeasure: valueSet(AllHostMeasures), AttrValue: {}, AttrLimit: {}}
}
