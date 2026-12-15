package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS CH-58: in a serial project any open PR of another task, whatever its class, holds the project.
func TestAdmitSerial(t *testing.T) {
	serial := Limits{Active: 2, Parked: 2, Serial: true}
	held := func(c PRClass, u Unpark) []OpenPR {
		return []OpenPR{{Task: "a1", PR: 7, Branch: heldBranch, Class: c, Unpark: u}}
	}
	high := Task{ID: "a2", Shape: ShapePR, Priority: PriorityHigh}
	cases := []struct {
		name  string
		task  Task
		prs   []OpenPR
		lim   Limits
		fix   bool
		admit bool
	}{
		{"CH-58_a_parked_pr_holds_a_high_task", high, held(ClassParked, UnparkOwner), serial, false, false},
		{"CH-58_a_pr_waiting_on_a_hold_holds_it", high, held(ClassParked, UnparkHold), serial, false, false},
		{"CH-58_an_active_pr_holds_it_below_max_active_prs", high, held(ClassActive, ""), serial, false, false},
		{"CH-58_a_live_run_without_a_pr_holds_it", high, []OpenPR{{Task: "a1", Class: ClassParked, Unpark: UnparkOwner}}, serial, false, false},
		{"CH-58_no_open_pr_admits", high, nil, serial, false, true},
		{"CH-58_the_holder_itself_resumes", Task{ID: "a1", Shape: ShapePR}, held(ClassParked, UnparkOwner), serial, false, true},
		{"CH-58_a_task_continuing_the_pr_starts", Task{ID: "a2", Shape: ShapePR, PR: 7}, held(ClassParked, UnparkOwner), serial, false, true},
		{"CH-58_the_fix_lane_starts", high, held(ClassParked, UnparkHold), serial, true, true},
		{"CH-58_a_plan_starts", Task{ID: "a2", Shape: ShapePlan}, held(ClassActive, ""), serial, false, true},
		{"CH-59_without_serial_a_high_task_passes_a_parked_pr", high, held(ClassParked, UnparkOwner), Limits{Active: 2, Parked: 1}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Admit(c.task, c.prs, c.lim, c.fix)
			if got.Admit != c.admit {
				t.Fatalf("Admit = %+v, want admit %v", got, c.admit)
			}
			if !got.Admit && (got.Ceiling || !got.Serial || got.Wait.Task != "a1") {
				t.Errorf("Admit = %+v, want a serial wait behind a1", got)
			}
		})
	}
	got := Admit(high, held(ClassParked, UnparkOwner), serial, false)
	if want := "waits (serial project: PR #7 of a1 is open)"; got.Reason() != want {
		t.Errorf("CH-58 Reason = %q, want %q", got.Reason(), want)
	}
}

// see SCENARIOS CH-58: a serial project also counts a started task with a live run and no PR yet.
func TestHeldOpen(t *testing.T) {
	live := []Run{{State: RunReported}}
	ended := []Run{{State: RunSucceeded}}
	cases := []struct {
		name   string
		task   Task
		runs   []Run
		serial bool
		want   OpenPR
		ok     bool
	}{
		{"CH-58_an_asking_task_with_a_live_run_holds", Task{ID: "a1", State: TaskNeedsOwner}, live, true, OpenPR{Task: "a1"}, true},
		{"CH-58_a_running_task_holds", Task{ID: "a1", State: TaskRunning}, []Run{{State: RunWorking}}, true, OpenPR{Task: "a1"}, true},
		{"CH-58_a_failed_task_with_an_ended_run_frees", Task{ID: "a1", State: TaskFailed}, ended, true, OpenPR{}, false},
		{"CH-58_a_queued_task_frees", Task{ID: "a1", State: TaskQueued}, live, true, OpenPR{}, false},
		{"CH-58_a_merging_task_frees", Task{ID: "a1", State: TaskPostMerge}, live, true, OpenPR{}, false},
		{"CH-58_a_canceled_task_frees", Task{ID: "a1", State: TaskCanceled}, live, true, OpenPR{}, false},
		{"CH-59_without_serial_a_live_run_holds_no_pr", Task{ID: "a1", State: TaskNeedsOwner}, live, false, OpenPR{}, false},
		{"CH-58_a_reported_pr_is_held_as_before", Task{ID: "a1", State: TaskPaused},
			[]Run{{State: RunSucceeded, Branch: heldBranch, Result: &Result{Kind: ResultDonePR, PR: 7}}}, true,
			OpenPR{Task: "a1", PR: 7, Branch: heldBranch}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := HeldOpen(c.task, c.runs, c.serial)
			if diff := cmp.Diff(c.want, got); diff != "" || ok != c.ok {
				t.Errorf("HeldOpen = %v, want %v (-want +got):\n%s", ok, c.ok, diff)
			}
		})
	}
}
