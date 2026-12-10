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

func TestAdmit(t *testing.T) {
	act := OpenPR{Task: "a1", PR: 7, Branch: heldBranch, Class: ClassActive}
	park := func(id TaskID, pr int) OpenPR {
		return OpenPR{Task: id, PR: pr, Class: ClassParked, Unpark: UnparkOwner}
	}
	waiting := func(id TaskID, pr int, u Unpark) OpenPR {
		return OpenPR{Task: id, PR: pr, Class: ClassParked, Unpark: u}
	}
	lim := Limits{Active: 1, Parked: 2}
	cases := []struct {
		name    string
		task    Task
		prs     []OpenPR
		lim     Limits
		fix     bool
		admit   bool
		ceiling bool
	}{
		{"CH-8_no_pr_admits", Task{ID: "a2", Shape: ShapePR}, nil, lim, false, true, false},
		{"CH-8_an_active_pr_at_the_limit_makes_new_work_wait", Task{ID: "a2", Shape: ShapePR}, []OpenPR{act}, lim, false, false, false},
		{"CH-8_a_raised_active_limit_admits", Task{ID: "a2", Shape: ShapePR}, []OpenPR{act}, Limits{Active: 2, Parked: 2}, false, true, false},
		{"CH-8_parked_prs_below_the_ceiling_admit", Task{ID: "a2", Shape: ShapePR}, []OpenPR{park("a1", 7), park("a3", 8)}, Limits{Active: 1, Parked: 3}, false, true, false},
		{"CH-8_parked_prs_do_not_count_as_active", Task{ID: "a2", Shape: ShapePR}, []OpenPR{park("a1", 7)}, lim, false, true, false},
		{"CH-8_the_parked_ceiling_refuses_ordinary_work", Task{ID: "a2", Shape: ShapePR}, []OpenPR{park("a1", 7), park("a3", 8)}, lim, false, false, true},
		{"CH-8_active_wait_comes_before_the_ceiling", Task{ID: "a2", Shape: ShapePR}, []OpenPR{act, park("a3", 8), park("a4", 9)}, lim, false, false, false},
		{"CH-8_a_zero_parked_limit_refuses_at_one", Task{ID: "a2", Shape: ShapePR}, []OpenPR{park("a1", 7)}, Limits{Active: 1}, false, false, true},
		{"CH-8_the_fix_lane_passes_both_limits", Task{ID: "a2", Shape: ShapePR}, []OpenPR{act, park("a3", 8), park("a4", 9)}, lim, true, true, false},
		{"CH-8_a_marked_fix_task_passes_both_limits", Task{ID: "a2", Shape: ShapePR, FixLane: true}, []OpenPR{act, park("a3", 8), park("a4", 9)}, lim, false, true, false},
		{"CH-8_the_holder_itself_resumes", Task{ID: "a1", Shape: ShapePR}, []OpenPR{act, park("a3", 8), park("a4", 9)}, lim, false, true, false},
		{"CH-8_a_task_naming_the_pr_continues", Task{ID: "a2", Shape: ShapePR, PR: 7}, []OpenPR{act}, lim, false, true, false},
		{"CH-8_a_task_naming_the_branch_continues", Task{ID: "a2", Shape: ShapePR, Branch: heldBranch}, []OpenPR{act}, lim, false, true, false},
		{"CH-8_a_task_naming_another_pr_waits", Task{ID: "a2", Shape: ShapePR, PR: 8}, []OpenPR{act}, lim, false, false, false},
		{"CH-8_a_chain_task_is_counted_like_any_other", Task{ID: "a2", Shape: ShapePR, After: []TaskID{"a0"}}, []OpenPR{act}, lim, false, false, false},
		{"CH-8_a_high_task_passes_the_parked_ceiling", Task{ID: "a2", Shape: ShapePR, Priority: PriorityHigh}, []OpenPR{park("a1", 7), park("a3", 8)}, lim, false, true, false},
		{"CH-8_a_high_task_still_waits_behind_the_active_pr", Task{ID: "a2", Shape: ShapePR, Priority: PriorityHigh}, []OpenPR{act, park("a3", 8), park("a4", 9)}, lim, false, false, false},
		{"CH-38_prs_waiting_on_a_hold_or_a_fix_never_reach_the_ceiling", Task{ID: "a2", Shape: ShapePR},
			[]OpenPR{park("a1", 7), waiting("a3", 8, UnparkHold), waiting("a4", 9, UnparkFix), waiting("a5", 10, UnparkFix)}, lim, false, true, false},
		{"CH-38_owner_parked_prs_still_reach_the_ceiling", Task{ID: "a2", Shape: ShapePR},
			[]OpenPR{park("a1", 7), waiting("a3", 8, UnparkFix), park("a4", 9)}, lim, false, false, true},
		{"CH-8_a_plan_starts", Task{ID: "a2", Shape: ShapePlan}, []OpenPR{act}, lim, false, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Admit(c.task, c.prs, c.lim, c.fix)
			if got.Admit != c.admit || got.Ceiling != c.ceiling {
				t.Errorf("Admit = %+v, want admit %v ceiling %v", got, c.admit, c.ceiling)
			}
			if !got.Admit && !got.Ceiling && !cmp.Equal(got.Wait, act) {
				t.Errorf("Wait = %+v, want %+v", got.Wait, act)
			}
		})
	}
	if got, want := act.WaitReason(), waitsA1; got != want {
		t.Errorf("WaitReason = %q, want %q", got, want)
	}
}

func TestAdmitCeilingNamesParked(t *testing.T) {
	prs := []OpenPR{{Task: "a1", PR: 7, Class: ClassParked, Unpark: UnparkOwner}, {Task: "a3", Class: ClassParked, Unpark: UnparkOwner},
		{Task: "a4", PR: 9, Class: ClassActive}}
	got := Admit(Task{ID: "a2", Shape: ShapePR}, prs[:2], Limits{Active: 1, Parked: 2}, false)
	if want := "waits (parked ceiling reached: PR #7 of a1, PR of a3)"; got.Reason() != want {
		t.Errorf("CH-8 Reason = %q, want %q", got.Reason(), want)
	}
}

// see SCENARIOS CH-38: the ceiling reason names the PRs waiting on a hold or a fix apart from the counted ones.
func TestAdmitCeilingNamesWaiting(t *testing.T) {
	prs := []OpenPR{{Task: "a1", PR: 7, Class: ClassParked, Unpark: UnparkOwner},
		{Task: "a3", PR: 8, Class: ClassParked, Unpark: UnparkHold}, {Task: "a4", PR: 9, Class: ClassParked, Unpark: UnparkOwner}}
	got := Admit(Task{ID: "a2", Shape: ShapePR}, prs, Limits{Active: 1, Parked: 2}, false)
	want := "waits (parked ceiling reached: PR #7 of a1, PR #9 of a4; not counted, waiting on a hold or fix: PR #8 of a3)"
	if got.Reason() != want {
		t.Errorf("CH-38 Reason = %q, want %q", got.Reason(), want)
	}
}

func TestClassOf(t *testing.T) {
	cases := []struct {
		state TaskState
		held  bool
		want  PRClass
	}{
		{TaskRunning, false, ClassActive}, {TaskQueued, false, ClassActive}, {TaskGating, false, ClassActive},
		{TaskGating, true, ClassParked}, {TaskPaused, false, ClassParked}, {TaskNeedsOwner, false, ClassParked},
		{TaskFailed, false, ClassParked}, {TaskDone, false, ClassFree}, {TaskCanceled, false, ClassFree},
		{TaskPostMerge, false, ClassFree},
	}
	for _, c := range cases {
		t.Run("CH-8_"+string(c.state), func(t *testing.T) {
			if got := ClassOf(c.state, c.held); got != c.want {
				t.Errorf("ClassOf(%s, %v) = %s, want %s", c.state, c.held, got, c.want)
			}
		})
	}
}

// apart is a stand-in for scope.Disjoint: two non-empty scopes are apart when they share no entry.
func apart(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	for _, p := range a {
		for _, q := range b {
			if p == q {
				return false
			}
		}
	}
	return true
}

// see SCENARIOS PK-12
func TestAdmitDisjoint(t *testing.T) {
	const webDir = "web/"
	web := OpenPR{Task: "a1", PR: 7, Class: ClassActive, Paths: []string{webDir}}
	docs := OpenPR{Task: "a3", PR: 8, Class: ClassActive, Paths: []string{"docs/"}}
	bare := OpenPR{Task: "a4", PR: 9, Class: ClassActive}
	task := func(paths ...string) Task { return Task{ID: "a2", Shape: ShapePR, AllowedPaths: paths} }
	lim := Limits{Active: 1, Parked: 2, Disjoint: 3, Apart: apart}
	cases := []struct {
		name  string
		task  Task
		prs   []OpenPR
		lim   Limits
		admit bool
		wait  OpenPR
	}{
		{"PK-12_a_disjoint_scope_is_admitted_past_max_active_prs", task("internal/"), []OpenPR{web}, lim, true, OpenPR{}},
		{"PK-12_disjoint_from_every_active_pr_is_admitted", task("internal/"), []OpenPR{web, docs}, lim, true, OpenPR{}},
		{"PK-12_an_overlapping_scope_waits_behind_the_overlapping_pr", task("docs/"), []OpenPR{web, docs}, lim, false, docs},
		{"PK-12_a_task_without_allowed_paths_waits", task(), []OpenPR{web}, lim, false, web},
		{"PK-12_an_active_pr_without_allowed_paths_makes_the_task_wait", task("internal/"), []OpenPR{web, bare}, lim, false, bare},
		{"PK-12_at_max_active_prs_disjoint_the_task_waits", task("internal/"), []OpenPR{web, docs},
			Limits{Active: 1, Parked: 2, Disjoint: 2, Apart: apart}, false, web},
		{"PK-12_disjoint_off_keeps_max_active_prs", task("internal/"), []OpenPR{web},
			Limits{Active: 1, Parked: 2, Disjoint: 1, Apart: apart}, false, web},
		{"PK-12_no_disjoint_check_fails_closed", task("internal/"), []OpenPR{web},
			Limits{Active: 1, Parked: 2, Disjoint: 3}, false, web},
		{"PK-12_the_parked_ceiling_still_holds", task("internal/"),
			[]OpenPR{web, {Task: "a5", PR: 10, Class: ClassParked, Unpark: UnparkOwner}, {Task: "a6", PR: 11, Class: ClassParked, Unpark: UnparkOwner}},
			lim, false, OpenPR{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Admit(c.task, c.prs, c.lim, false)
			if got.Admit != c.admit {
				t.Errorf("Admit = %+v, want admit %v", got, c.admit)
			}
			if diff := cmp.Diff(c.wait, got.Wait); diff != "" {
				t.Errorf("Wait (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS PK-12: an active PR carries its task's allowed_paths for the disjoint check.
func TestHeldPRCarriesPaths(t *testing.T) {
	paths := []string{"site/"}
	got, ok := HeldPR(Task{ID: "a1", State: TaskRunning, PR: 41, AllowedPaths: paths}, []Run{{}})
	if diff := cmp.Diff(OpenPR{Task: "a1", PR: 41, Paths: paths}, got); diff != "" || !ok {
		t.Errorf("PK-12 HeldPR = %v (-want +got):\n%s", ok, diff)
	}
}
