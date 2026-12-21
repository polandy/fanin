package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS FX-6
func TestWaitsForCycle(t *testing.T) {
	tests := []struct {
		name  string
		edges [][2]TaskID
		want  []TaskID
	}{
		{"FX-6_no_edges_no_cycle", nil, nil},
		{"FX-6_a_chain_is_no_cycle", [][2]TaskID{{"a", "b"}, {"b", "c"}}, nil},
		{"FX-6_two_tasks_that_wait_on_each_other", [][2]TaskID{{"f2", "f1"}, {"f1", "f2"}}, []TaskID{"f1", "f2"}},
		{"FX-6_a_cycle_behind_a_chain_starts_at_its_smallest_id",
			[][2]TaskID{{"a", "z"}, {"z", "x"}, {"x", "y"}, {"y", "z"}}, []TaskID{"x", "y", "z"}},
		{"FX-6_a_self_edge_is_dropped", [][2]TaskID{{"a", "a"}}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := WaitsFor{}
			for _, e := range tt.edges {
				g.Add(e[0], e[1])
			}
			if diff := cmp.Diff(tt.want, g.Cycle()); diff != "" {
				t.Errorf("Cycle() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS FX-4
func TestLeavesLane(t *testing.T) {
	for _, s := range AllTaskStates {
		want := s.Terminal() || s == TaskPostMerge || s == TaskNeedsOwner || s == TaskPaused || s == TaskFailed
		t.Run("FX-4_"+string(s), func(t *testing.T) {
			if got := LeavesLane(s); got != want {
				t.Errorf("LeavesLane(%s) = %v, want %v", s, got, want)
			}
		})
	}
	for _, s := range []TaskState{TaskQueued, TaskRunning, TaskGating} {
		if LeavesLane(s) {
			t.Errorf("FX-4: LeavesLane(%s) = true, want false: the task keeps its slot", s)
		}
	}
}
