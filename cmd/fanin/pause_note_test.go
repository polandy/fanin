package main

import (
	"testing"

	"github.com/polandy/fanin/internal/api/wire"
)

// see SCENARIOS FP-20
func TestPauseNoteFixLane(t *testing.T) {
	for _, tc := range []struct {
		name string
		info wire.ProjectInfo
		want string
	}{
		{"FP-20_fix_lane_open", wire.ProjectInfo{Name: projAlpha, Paused: true, FixLane: &wire.FixLane{Task: "f1"}},
			"project paused (fix lane open)"},
		{"FP-20_no_fix_lane", wire.ProjectInfo{Name: projAlpha, Paused: true}, "project paused"},
		{"FP-20_not_paused", wire.ProjectInfo{Name: projAlpha, FixLane: &wire.FixLane{Task: "f1"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := pauseNote(wire.Snapshot{ProjectInfo: []wire.ProjectInfo{tc.info}}, projAlpha); got != tc.want {
				t.Errorf("pauseNote = %q, want %q", got, tc.want)
			}
		})
	}
}
