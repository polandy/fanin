package main

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api"
	"github.com/polandy/fanin/internal/config"
)

// see SCENARIOS UI-9: every project's host and max_parallel feed the host capacity, in config order.
func TestPlacement(t *testing.T) {
	cfg := config.Config{Projects: []config.Project{
		{Name: "b", Host: config.HostLocal, MaxParallel: 2},
		{Name: "a", Host: "nuc", MaxParallel: 1},
	}}
	want := []api.ProjectPlacement{
		{Project: "b", Host: config.HostLocal, MaxParallel: 2},
		{Project: "a", Host: "nuc", MaxParallel: 1},
	}
	if diff := cmp.Diff(want, placement(cfg)); diff != "" {
		t.Errorf("placement (-want +got):\n%s", diff)
	}
	several := config.Config{Projects: []config.Project{
		{Name: "c", Host: "nuc", Hosts: []string{"nuc", config.HostLocal}, MaxParallel: 3},
	}}
	want = []api.ProjectPlacement{
		{Project: "c", Host: "nuc", MaxParallel: 3},
		{Project: "c", Host: config.HostLocal, MaxParallel: 3},
	}
	if diff := cmp.Diff(want, placement(several)); diff != "" {
		t.Errorf("placement of a project on several hosts, LD-12 (-want +got):\n%s", diff)
	}
	if got := placement(config.Config{}); got == nil || len(got) != 0 {
		t.Errorf("placement of no projects = %#v, want an empty list", got)
	}
}
