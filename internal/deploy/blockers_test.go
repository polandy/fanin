package deploy

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS DP-9: every phase a restart would cut off is named with its wait class, in the order deploy ready
// prints them (DP-3, DP-5, DP-6); only a merge or a post-merge step holds the self-deploy trigger back.
func TestDP9Blockers(t *testing.T) {
	p := Phases{
		Leases:    []Lease{{Kind: model.LeaseReview, TaskID: "t3"}, {Kind: "custom", TaskID: "t4"}},
		Verifying: []string{"r9"},
		PostMerge: []string{"t1"},
		Locks:     []Lock{{Project: "fanin", Holder: "t2"}},
		Starting:  []Run{{ID: "r5", TaskID: "t5"}},
	}
	want := []Blocker{
		{model.WaitActivity, "review of task t3 is in flight"},
		{model.WaitActivity, "custom of task t4 is in flight"},
		{model.WaitActivity, "verify of run r9 is in flight"},
		{model.WaitPostMerge, "task t1 is in post-merge"},
		{model.WaitMerge, "project fanin is locked by t2"},
		{model.WaitSpawn, "run r5 of task t5 is starting"},
	}
	if diff := cmp.Diff(want, Blockers(p)); diff != "" {
		t.Errorf("Blockers (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want[:3], InFlight(p)); diff != "" {
		t.Errorf("InFlight (-want +got):\n%s", diff)
	}
	if got := Blockers(Phases{}); len(got) != 0 {
		t.Errorf("Blockers of nothing = %v, want none", got)
	}
	for _, b := range want {
		if got, holds := b.HoldsTrigger(), b.Wait == model.WaitMerge || b.Wait == model.WaitPostMerge; got != holds {
			t.Errorf("%q HoldsTrigger = %v, want %v", b.Text, got, holds)
		}
	}
	if diff := cmp.Diff([]string{"task t1 is in post-merge"}, Texts(want[3:4])); diff != "" {
		t.Errorf("Texts (-want +got):\n%s", diff)
	}
}
