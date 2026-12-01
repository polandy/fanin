package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// heldBranch is the branch of the PR the tests hold open.
const heldBranch = "feat/x"

func TestHeldPR(t *testing.T) {
	reported := []Run{{Branch: heldBranch, Result: &Result{Kind: ResultDonePR, PR: 7}}, {}}
	cases := []struct {
		name string
		task Task
		runs []Run
		want OpenPR
		ok   bool
	}{
		{"CH-8_a_reported_pr_is_held", Task{ID: "a1", State: TaskPaused}, reported,
			OpenPR{Task: "a1", PR: 7, Branch: heldBranch}, true},
		{"CH-8_a_continued_pr_is_held_once_started", Task{ID: "a1", State: TaskRunning, PR: 41, Branch: "feat/y"},
			[]Run{{}}, OpenPR{Task: "a1", PR: 41, Branch: "feat/y"}, true},
		{"CH-8_a_task_never_started_holds_none", Task{ID: "a1", State: TaskQueued, PR: 41}, nil, OpenPR{}, false},
		{"CH-8_a_run_without_a_pr_holds_none", Task{ID: "a1", State: TaskRunning}, []Run{{}}, OpenPR{}, false},
		{"CH-8_a_done_task_holds_none", Task{ID: "a1", State: TaskDone}, reported, OpenPR{}, false},
		{"CH-8_a_canceled_task_holds_none", Task{ID: "a1", State: TaskCanceled}, reported, OpenPR{}, false},
		{"CH-8_a_merging_task_holds_none", Task{ID: "a1", State: TaskPostMerge}, reported, OpenPR{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := HeldPR(c.task, c.runs)
			if diff := cmp.Diff(c.want, got); diff != "" || ok != c.ok {
				t.Errorf("HeldPR = %v (-want +got):\n%s", ok, diff)
			}
		})
	}
}

func TestPileUp(t *testing.T) {
	open := []OpenPR{{Task: "a1", PR: 7, Branch: heldBranch}}
	cases := []struct {
		name string
		task Task
		open []OpenPR
		ok   bool
	}{
		{"CH-8_new_work_waits_behind_an_open_pr", Task{ID: "a2", Shape: ShapePR}, open, true},
		{"CH-8_an_owner_task_waits_too", Task{ID: "a2", Shape: ShapePR, OwnerTask: true}, open, true},
		{"CH-8_no_open_pr_no_wait", Task{ID: "a2", Shape: ShapePR}, nil, false},
		{"CH-8_the_holder_itself_starts", Task{ID: "a1", Shape: ShapePR}, open, false},
		{"CH-8_a_task_naming_the_pr_starts", Task{ID: "a2", Shape: ShapePR, PR: 7}, open, false},
		{"CH-8_a_task_naming_the_branch_starts", Task{ID: "a2", Shape: ShapePR, Branch: heldBranch}, open, false},
		{"CH-8_a_task_naming_another_pr_waits", Task{ID: "a2", Shape: ShapePR, PR: 8}, open, true},
		{"CH-8_a_stack_starts", Task{ID: "a2", Shape: ShapePR, After: []TaskID{"a0"}}, open, false},
		{"CH-8_a_plan_starts", Task{ID: "a2", Shape: ShapePlan}, open, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := PileUp(c.task, c.open)
			if ok != c.ok || (ok && got != open[0]) {
				t.Errorf("PileUp = %+v, %v; want ok %v", got, ok, c.ok)
			}
		})
	}
	if got, want := open[0].Reason(), "waits on open PR #7 of a1: one open PR per project"; got != want {
		t.Errorf("Reason = %q, want %q", got, want)
	}
}
