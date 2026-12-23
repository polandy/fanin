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

// TestLatestPerCheckUnexpandedName (see SCENARIOS GH-102): a cancelled matrix check never expanded by an older run.
func TestLatestPerCheckUnexpandedName(t *testing.T) {
	const literal = "${{ matrix.suite }} (${{ matrix.engine }})"
	run := func(name, workflow string, state forge.CheckState, runID int64) forge.Check {
		return forge.Check{Name: name, Workflow: workflow, State: state, RunID: runID}
	}
	green := run("e2e (chromium)", "ci", forge.CheckSuccess, 2)
	cancelled := func(runID int64, started, updated int) forge.Check {
		c := run(literal, "ci", forge.CheckCancelled, runID)
		at := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
		c.StartedAt, c.UpdatedAt = at.Add(time.Duration(started)*time.Second), at.Add(time.Duration(updated)*time.Second)
		return c
	}
	tests := []struct {
		name   string
		checks []forge.Check
		want   []forge.CheckState
	}{
		{"GH-102_an_older_cancelled_literal_name_is_dropped_beside_a_newer_run", []forge.Check{
			run(literal, "ci", forge.CheckCancelled, 1), green}, []forge.CheckState{forge.CheckSuccess}},
		{"GH-102_a_cancelled_literal_name_of_the_only_run_stays_cancelled", []forge.Check{
			run(literal, "ci", forge.CheckCancelled, 1)}, []forge.CheckState{forge.CheckCancelled}},
		{"GH-102_a_newer_run_of_another_workflow_drops_nothing", []forge.Check{
			run(literal, "ci", forge.CheckCancelled, 1), run("lint", "other", forge.CheckSuccess, 2)},
			[]forge.CheckState{forge.CheckCancelled, forge.CheckSuccess}},
		{"GH-102_a_failed_literal_name_stays_failed", []forge.Check{
			run(literal, "ci", forge.CheckFailure, 1), green},
			[]forge.CheckState{forge.CheckFailure, forge.CheckSuccess}},
		{"GH-102_a_cancelled_ordinary_name_of_an_older_run_stays_cancelled", []forge.Check{
			run("docs", "ci", forge.CheckCancelled, 1), green},
			[]forge.CheckState{forge.CheckCancelled, forge.CheckSuccess}},
		{"GH-102_a_cancelled_literal_name_without_a_run_id_stays_cancelled", []forge.Check{
			run(literal, "ci", forge.CheckCancelled, 0), green},
			[]forge.CheckState{forge.CheckCancelled, forge.CheckSuccess}},
		{"GH-102_the_newest_run_keeps_its_literal_name_on_a_completion_tie", []forge.Check{
			cancelled(2, 0, 1), cancelled(1, 0, 1), green},
			[]forge.CheckState{forge.CheckCancelled, forge.CheckSuccess}},
		{"GH-102_the_newest_run_keeps_its_literal_name_when_the_older_completes_later", []forge.Check{
			cancelled(1, 0, 5), cancelled(2, 1, 2), green},
			[]forge.CheckState{forge.CheckCancelled, forge.CheckSuccess}},
		{"GH-102_a_pending_newer_run_drops_the_older_literal_name", []forge.Check{
			run(literal, "ci", forge.CheckCancelled, 1), run("e2e (chromium)", "ci", forge.CheckPending, 2)},
			[]forge.CheckState{forge.CheckPending}},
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
