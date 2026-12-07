package forge_test

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/forge"
)

// TestLatestPerCheckCompletion (see SCENARIOS GH-27): of finished runs of one check the latest completed counts.
func TestLatestPerCheckCompletion(t *testing.T) {
	at := func(min int) time.Time { return time.Date(2026, 12, 7, 9, min, 0, 0, time.UTC) }
	run := func(workflow string, state forge.CheckState, started, updated int) forge.Check {
		return forge.Check{Name: "screenshots comment", Workflow: workflow, State: state, StartedAt: at(started),
			UpdatedAt: at(updated)}
	}
	tests := []struct {
		name   string
		checks []forge.Check
		want   []forge.CheckState
	}{
		{"GH-27_old_fail_and_new_pass_is_green", []forge.Check{
			run("w", forge.CheckFailure, 0, 1), run("w", forge.CheckSuccess, 5, 6)}, []forge.CheckState{forge.CheckSuccess}},
		{"GH-27_old_pass_and_new_fail_is_red", []forge.Check{
			run("w", forge.CheckSuccess, 0, 1), run("w", forge.CheckFailure, 5, 6)}, []forge.CheckState{forge.CheckFailure}},
		{"GH-27_old_fail_and_new_run_in_progress_is_pending", []forge.Check{
			run("w", forge.CheckFailure, 0, 1), {Name: "screenshots comment", Workflow: "w", State: forge.CheckPending,
				StartedAt: at(5), UpdatedAt: at(5)}}, []forge.CheckState{forge.CheckPending}},
		{"GH-27_the_same_name_from_two_apps_counts_twice", []forge.Check{
			run("a", forge.CheckFailure, 0, 1), run("b", forge.CheckSuccess, 5, 6)},
			[]forge.CheckState{forge.CheckFailure, forge.CheckSuccess}},
		{"GH-27_a_run_that_started_first_but_finished_last_is_the_newest_result", []forge.Check{
			run("w", forge.CheckSuccess, 5, 6), run("w", forge.CheckFailure, 0, 9)}, []forge.CheckState{forge.CheckFailure}},
		{"GH-27_the_order_of_the_rollup_does_not_matter", []forge.Check{
			run("w", forge.CheckSuccess, 5, 6), run("w", forge.CheckFailure, 0, 1)}, []forge.CheckState{forge.CheckSuccess}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := []forge.CheckState{}
			for _, c := range forge.LatestPerCheck(tt.checks) {
				got = append(got, c.State)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("states (-want +got):\n%s", diff)
			}
		})
	}
}
