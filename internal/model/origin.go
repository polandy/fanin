package model

// Origin says where a task came from (SCENARIOS SF-88).
type Origin string

// The origins; the empty origin is a task archived before its origin was recorded.
const (
	OriginPlanned  Origin = "planned"
	OriginFix      Origin = "fix"
	OriginFollowUp Origin = "follow_up"
	OriginUnknown  Origin = ""
)

// Origins lists every origin in the order they are shown.
var Origins = []Origin{OriginPlanned, OriginFix, OriginFollowUp, OriginUnknown}

// ParseOrigin reads a stored origin; anything outside Origins is ErrUnknownValue.
func ParseOrigin(s string) (Origin, error) { return parse("origin", s, Origins) }
