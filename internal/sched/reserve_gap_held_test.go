package sched

import (
	"testing"

	"github.com/polandy/fanin/internal/config"
)

// see SCENARIOS CH-74
func TestGapHeld(t *testing.T) {
	t.Run("CH-74_dispatch_waits_while_a_gap_scan_of_the_project_is_in_flight", func(t *testing.T) {
		s := &Scheduler{d: Deps{Clashes: newFakeClashes(mig0104)}}
		s.gaps = gapState{scans: map[string]int{projAlpha: 1}}
		held, err := s.gapHeld(t.Context(), config.Project{Name: projAlpha, ReserveNumbers: true})
		if err != nil || !held {
			t.Errorf("gapHeld with a scan in flight = %v, %v; want true, nil", held, err)
		}
	})
}
