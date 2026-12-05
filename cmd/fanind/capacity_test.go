package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/stats"
)

// TestCapacityOfSF12: see SCENARIOS SF-12. a host's slots are the max_parallel of its projects; local comes first, a host without
// projects has none.
func TestCapacityOfSF12(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{"nuc": {Name: "nuc"}, "box": {Name: "box"}},
		Projects: []config.Project{
			{Name: "a", Host: "nuc", MaxParallel: 2}, {Name: "b", Host: config.HostLocal, MaxParallel: 1},
			{Name: "c", Host: "nuc", MaxParallel: 3},
		},
	}
	want := []stats.HostCapacity{
		{Host: config.HostLocal, Slots: 1, Reachable: true},
		{Host: "box", Slots: 0, Reachable: true},
		{Host: "nuc", Slots: 5, Reachable: true},
	}
	if d := cmp.Diff(want, capacityOf(cfg)); d != "" {
		t.Errorf("capacityOf (-want +got):\n%s", d)
	}
}
