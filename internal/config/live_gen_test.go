package config

import "testing"

// see SCENARIOS AC-18: every Set of the live config is a new generation, which the snapshot's ETag names.
func TestAC18LiveGenerationCountsSets(t *testing.T) {
	cfg, _ := mustLoad(t, baseTree())
	live := NewLive(cfg)
	if got := live.Generation(); got != 0 {
		t.Fatalf("Generation = %d before any Set, want 0", got)
	}
	live.Set(cfg)
	live.Set(cfg)
	if got := live.Generation(); got != 2 {
		t.Errorf("Generation = %d after two Sets, want 2", got)
	}
}
