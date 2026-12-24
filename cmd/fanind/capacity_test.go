package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/config"
	"github.com/polandy/fanin/internal/model"
)

// TestCapacityOfSF12: see SCENARIOS SF-12. a host's slots are the max_parallel of its projects; local comes first, a host without
// projects has none.
const hostBox = "box"

func TestCapacityOfSF12(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{hostNUC: {Name: hostNUC}, hostBox: {Name: hostBox}},
		Projects: []config.Project{
			{Name: "a", Host: hostNUC, MaxParallel: 2}, {Name: "b", Host: config.HostLocal, MaxParallel: 1},
			{Name: "c", Host: hostNUC, MaxParallel: 3},
		},
	}
	want := []model.HostCapacity{
		{Host: config.HostLocal, Slots: 1, Reachable: true},
		{Host: hostBox, Slots: 0, Reachable: true},
		{Host: hostNUC, Slots: 5, Reachable: true},
	}
	if d := cmp.Diff(want, capacityOf(cfg)); d != "" {
		t.Errorf("capacityOf (-want +got):\n%s", d)
	}
}

// TestCapacityOfAProjectOnSeveralHosts covers SCENARIOS LD-12: every host a project lists can get all its workers, so
// its max_parallel counts on each.
func TestCapacityOfAProjectOnSeveralHosts(t *testing.T) {
	cfg := config.Config{
		Hosts: map[string]config.Host{hostNUC: {Name: hostNUC}, hostBox: {Name: hostBox}},
		Projects: []config.Project{
			{Name: "a", Host: config.HostLocal, Hosts: []string{config.HostLocal, hostBox}, MaxParallel: 2},
			{Name: "b", Host: hostBox, MaxParallel: 1},
		},
	}
	want := []model.HostCapacity{
		{Host: config.HostLocal, Slots: 2, Reachable: true},
		{Host: hostBox, Slots: 3, Reachable: true},
		{Host: hostNUC, Slots: 0, Reachable: true},
	}
	if d := cmp.Diff(want, capacityOf(cfg)); d != "" {
		t.Errorf("capacityOf (-want +got):\n%s", d)
	}
}
