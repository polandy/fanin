package model

import "testing"

// TestEventTypeDaemonCR1 covers SCENARIOS CR-1, RP-16: only config_reloaded, capacity_changed, drain_started, drain_ended,
// event_rate_exceeded, host_state (RH-28), host_load (LD-9), verify_hold_started (WD-39) and host_idle (LD-22) are
// events of fanind itself; autonomy_set (AU-23) has no project for the global setting.
func TestEventTypeDaemonCR1(t *testing.T) {
	for _, typ := range AllEventTypes {
		if got, want := typ.Daemon(), typ == EventConfigReloaded || typ == EventCapacityChanged || typ == EventDrainStarted ||
			typ == EventDrainEnded || typ == EventRateExceeded || typ == EventHostState ||
			typ == EventHostLoad || typ == EventVerifyHoldStarted || typ == EventAutonomySet ||
			typ == EventHostIdle; got != want {
			t.Errorf("%s.Daemon() = %v, want %v", typ, got, want)
		}
	}
	if _, err := ParseEventType(string(EventConfigReloaded)); err != nil {
		t.Errorf("ParseEventType(config_reloaded) = %v", err)
	}
}

// TestEventClassesSQ25: see SCENARIOS SQ-24, SQ-25. Every event type is classified, a daemon type and the
// state-carrying types are never limited, and an unlisted type is an observation.
func TestEventClassesSQ25(t *testing.T) {
	for _, typ := range AllEventTypes {
		c, ok := EventClasses[typ]
		if !ok {
			t.Errorf("event type %s has no class; add it to EventClasses as state or observation", typ)
			continue
		}
		if c != EventClassState && c != EventClassObservation {
			t.Errorf("event type %s has class %q, want state or observation", typ, c)
		}
		if typ.Daemon() && c != EventClassState {
			t.Errorf("daemon event type %s is %s, want state: its event_suppressed would have no project", typ, c)
		}
	}
	for typ := range EventClasses {
		if _, err := ParseEventType(string(typ)); err != nil {
			t.Errorf("EventClasses lists %s, which is not in AllEventTypes", typ)
		}
	}
	for _, typ := range []EventType{EventTaskState, EventRunState, EventMerged, EventQuestionAsked,
		EventQuestionAnswered, EventHoldSet, EventHoldLifted, EventHoldPassed, EventSuppressed} {
		if got := typ.Class(); got != EventClassState {
			t.Errorf("%s.Class() = %s, want state", typ, got)
		}
	}
	if got := EventType("new_type").Class(); got != EventClassObservation {
		t.Errorf("an unlisted type's Class() = %s, want observation", got)
	}
}
