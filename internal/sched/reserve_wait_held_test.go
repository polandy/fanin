package sched

import (
	"context"
	"testing"
)

// see SCENARIOS CH-74
func TestReserveWaitHeldWhileScanRuns(t *testing.T) {
	parallel(t)
	t.Run("CH-74_a_scan_in_flight_holds_dispatch", func(t *testing.T) {
		r, _, _ := reserveRig(t)
		var held bool
		var err error
		r.onLoop(func(ctx context.Context) {
			p := r.alpha()
			if _, err = r.s.gapHeld(ctx, p); err != nil {
				return
			}
			r.s.gaps.scans[p.Name]++
			held, err = r.s.gapHeld(ctx, p)
			r.s.gaps.scans[p.Name]--
		})
		if err != nil {
			t.Fatal(err)
		}
		if !held {
			t.Error("gapHeld = false with a scan in flight, want true")
		}
	})
}
