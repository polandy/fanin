package sched

import (
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/clock"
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

// see SCENARIOS CH-74
func TestGapReadStoreFailure(t *testing.T) {
	t.Run("CH-74_unreadable_holders_are_an_error_and_plan_no_move", func(t *testing.T) {
		cfg := mergeConfig()
		cfg.Projects[0].ReserveNumbers = true
		s := &Scheduler{d: Deps{Clashes: newFakeClashes(mig0104), Store: closedStore(t, clock.NewManual(epoch))}}
		plans, err := s.gapRead(t.Context(), cfg.Projects[0])
		if err == nil || !strings.Contains(err.Error(), "read the holders of "+migSeries) || plans != nil {
			t.Errorf("gapRead on a closed store = %v, %v; want no plan and the unread holders of %s", plans, err, migSeries)
		}
	})
}
