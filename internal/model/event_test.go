package model

import "testing"

// TestEventTypeDaemonCR1 covers SCENARIOS CR-1, RP-16: only config_reloaded, capacity_changed, drain_started and drain_ended are
// events of fanind itself.
func TestEventTypeDaemonCR1(t *testing.T) {
	for _, typ := range AllEventTypes {
		if got, want := typ.Daemon(), typ == EventConfigReloaded || typ == EventCapacityChanged || typ == EventDrainStarted ||
			typ == EventDrainEnded; got != want {
			t.Errorf("%s.Daemon() = %v, want %v", typ, got, want)
		}
	}
	if _, err := ParseEventType(string(EventConfigReloaded)); err != nil {
		t.Errorf("ParseEventType(config_reloaded) = %v", err)
	}
}
