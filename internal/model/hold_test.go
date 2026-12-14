package model

import (
	"errors"
	"testing"
)

// fixID is the fix task of the ci holds below.
const fixID TaskID = "fix1"

// see SCENARIOS MG-4, MG-8, MG-31
func TestHoldStopsMerge(t *testing.T) {
	for _, tc := range []struct {
		name string
		hold Hold
		task TaskID
		pr   int
		want bool
	}{
		{"MG-4_a_merge_hold_stops_every_merge", Hold{Kind: HoldMerge}, "t1", 42, true},
		{"MG-8_a_ci_hold_spares_its_fix_task", Hold{Kind: HoldCI, FixTask: fixID}, fixID, 42, false},
		{"MG-8_a_ci_hold_stops_another_task", Hold{Kind: HoldCI, FixTask: fixID}, "t1", 42, true},
		{"MG-31_a_release_hold_spares_its_own_PR", Hold{Kind: HoldRelease, PR: 7}, "rel", 7, false},
		{"MG-31_a_release_hold_stops_another_PR", Hold{Kind: HoldRelease, PR: 7}, "t1", 42, true},
		{"MG-31_a_release_hold_stops_a_task_without_a_PR", Hold{Kind: HoldRelease, PR: 7}, "t1", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.hold.StopsMerge(tc.task, tc.pr); got != tc.want {
				t.Errorf("StopsMerge(%s, %d) = %t, want %t", tc.task, tc.pr, got, tc.want)
			}
		})
	}
}

// see SCENARIOS FX-2
func TestParseHoldScope(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    HoldScope
		wantErr bool
	}{
		{"base", HoldScopeBase, false},
		{"branches", HoldScopeBranches, false},
		{"", "", true},
		{"everything", "", true},
	} {
		t.Run("FX-2_scope_"+tc.in, func(t *testing.T) {
			got, err := ParseHoldScope(tc.in)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Errorf("ParseHoldScope(%q) = %q %v, want %q (error %t)", tc.in, got, err, tc.want, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, ErrUnknownValue) {
				t.Errorf("ParseHoldScope(%q) error = %v, want ErrUnknownValue", tc.in, err)
			}
		})
	}
}
