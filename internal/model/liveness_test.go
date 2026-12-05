package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	waitsA1         = "waits (active PR #7 of a1)"
	mergeA1         = "merge or close PR #7 of a1, or cancel a1"
	waitsCeiling    = "waits (parked ceiling reached: PR #7 of a1, PR #8 of a3)"
	resolveParked   = "resolve a parked PR: fix what it waits on, or cancel its task"
	eventMergeA1    = "merge of PR #7 of a1"
	eventOwnerParks = "unpark of PR #7 of a1 (owner), unpark of PR #8 of a3 (owner)"
	eventFixParks   = "unpark of PR #7 of a1 (fix_merged), unpark of PR #8 of a3 (fix_merged)"
	eventMixedParks = "unpark of PR #7 of a1 (fix_merged), unpark of PR #8 of a3 (owner)"
	eventH1         = "hold h1 lifted"
	liftH1          = "fix the cause of hold h1 and run fanin hold lift"
	liftH2          = "fix the cause of hold h2 and run fanin hold lift"
	heldCIH1        = "held (ci h1): " + redMain
	redMain         = "main is red"
)

// see SCENARIOS WD-14
func TestEvaluate(t *testing.T) {
	lim := Limits{Active: 1, Parked: 2}
	ready := []Task{{ID: "a2", Shape: ShapePR}}
	act := OpenPR{Task: "a1", PR: 7, Class: ClassActive}
	park := func(id TaskID, pr int, u Unpark) OpenPR {
		return OpenPR{Task: id, PR: pr, Class: ClassParked, Unpark: u}
	}
	cases := []struct {
		name string
		in   LivenessInput
		want []Skip
		dead bool
		go_  bool
	}{
		{name: "WD-14_no_ready_task_is_no_deadlock", in: LivenessInput{Limits: lim, Open: []OpenPR{act}}},
		{name: "WD-14_a_ready_task_with_no_skip_is_startable", in: LivenessInput{Ready: ready, Limits: lim}, go_: true},
		{name: "WD-14_a_worker_that_runs_keeps_the_invariant", in: LivenessInput{Ready: ready, Busy: 1, Limits: lim,
			Open: []OpenPR{park("a1", 7, UnparkOwner), park("a3", 8, UnparkOwner)}},
			want: []Skip{{Task: "a2", Kind: SkipParkedCeiling, Class: ReasonOwner,
				Event:  eventOwnerParks,
				Detail: waitsCeiling, Action: resolveParked}}},
		{name: "WD-14_an_active_pr_is_a_live_self_reason", in: LivenessInput{Ready: ready, Limits: lim, Open: []OpenPR{act}},
			want: []Skip{{Task: "a2", Kind: SkipActivePR, Class: ReasonSelf, Event: eventMergeA1, Live: true,
				Detail: waitsA1, Action: mergeA1, Wait: act}}},
		{name: "WD-14_a_ceiling_of_owner_parks_with_no_question_is_a_deadlock", dead: true,
			in: LivenessInput{Ready: ready, Limits: lim, Open: []OpenPR{park("a1", 7, UnparkOwner), park("a3", 8, UnparkOwner)}},
			want: []Skip{{Task: "a2", Kind: SkipParkedCeiling, Class: ReasonOwner,
				Event:  eventOwnerParks,
				Detail: waitsCeiling, Action: resolveParked}}},
		{name: "WD-14_an_owner_question_names_the_ceiling_reason", in: LivenessInput{Ready: ready, Limits: lim, Asked: true,
			Open: []OpenPR{park("a1", 7, UnparkOwner), park("a3", 8, UnparkOwner)}},
			want: []Skip{{Task: "a2", Kind: SkipParkedCeiling, Class: ReasonOwner,
				Event:  eventOwnerParks,
				Detail: waitsCeiling, Action: resolveParked,
				Live: true}}},
		{name: "WD-14_a_parked_pr_waiting_for_a_running_fix_is_live", in: LivenessInput{Ready: ready, Limits: lim,
			Open:  []OpenPR{park("a1", 7, UnparkFix), park("a3", 8, UnparkOwner)},
			Tasks: []Task{{ID: "f1", FixLane: true, State: TaskRunning}}},
			want: []Skip{{Task: "a2", Kind: SkipParkedCeiling, Class: ReasonSelf,
				Event:  eventMixedParks,
				Detail: waitsCeiling, Action: resolveParked,
				Live: true}}},
		{name: "WD-14_a_parked_pr_waiting_for_a_parked_fix_is_dead", dead: true, in: LivenessInput{Ready: ready, Limits: lim,
			Open:  []OpenPR{park("a1", 7, UnparkFix), park("a3", 8, UnparkFix)},
			Tasks: []Task{{ID: "f1", FixLane: true, State: TaskNeedsOwner}}},
			want: []Skip{{Task: "a2", Kind: SkipParkedCeiling, Class: ReasonSelf,
				Event:  eventFixParks,
				Detail: waitsCeiling, Action: resolveParked}}},
		{name: "WD-14_a_ci_hold_with_an_armed_timer_is_live", in: LivenessInput{Ready: ready, Limits: lim,
			Holds: []Hold{{ID: "h1", Kind: HoldCI, FixTask: "f1", Reason: redMain}}, CITimers: map[TaskID]bool{"f1": true}},
			want: []Skip{{Task: "a2", Kind: SkipHold, Class: ReasonSelf, Event: eventH1, Live: true,
				Detail: heldCIH1, Action: liftH1}}},
		{name: "WD-14_a_ci_hold_without_timer_or_running_fix_is_dead", dead: true, in: LivenessInput{Ready: ready, Limits: lim,
			Holds: []Hold{{ID: "h1", Kind: HoldCI, FixTask: "f1", Reason: redMain}}},
			want: []Skip{{Task: "a2", Kind: SkipHold, Class: ReasonSelf, Event: eventH1,
				Detail: heldCIH1, Action: liftH1}}},
		{name: "WD-14_a_ci_hold_with_a_running_fix_is_live", in: LivenessInput{Ready: ready, Limits: lim,
			Holds: []Hold{{ID: "h1", Kind: HoldCI, FixTask: "f1", Reason: redMain}},
			Tasks: []Task{{ID: "f1", State: TaskGating}}},
			want: []Skip{{Task: "a2", Kind: SkipHold, Class: ReasonSelf, Event: eventH1, Live: true,
				Detail: heldCIH1, Action: liftH1}}},
		{name: "WD-14_a_stop_hold_is_an_owner_reason_live_only_with_a_question", dead: true,
			in: LivenessInput{Ready: ready, Limits: lim, Holds: []Hold{{ID: "h2", Kind: HoldStop, Reason: "hook failed"}}},
			want: []Skip{{Task: "a2", Kind: SkipHold, Class: ReasonOwner, Event: "hold h2 lifted",
				Detail: "held (stop h2): hook failed", Action: liftH2}}},
		{name: "WD-14_the_fix_task_of_a_ci_hold_passes_it", in: LivenessInput{Ready: []Task{{ID: "f1", FixLane: true}},
			Limits: lim, Holds: []Hold{{ID: "h1", Kind: HoldCI, FixTask: "f1"}}}, go_: true},
		{name: "WD-14_one_live_reason_among_dead_ones_is_no_deadlock", in: LivenessInput{
			Ready: []Task{{ID: "a2", Shape: ShapePR}, {ID: "a3", Shape: ShapePR, PR: 7}}, Limits: lim,
			Open: []OpenPR{act}},
			want: []Skip{{Task: "a2", Kind: SkipActivePR, Class: ReasonSelf, Event: eventMergeA1, Live: true,
				Detail: waitsA1, Action: mergeA1, Wait: act}}, go_: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Evaluate(c.in)
			if diff := cmp.Diff(c.want, got.Skips); diff != "" {
				t.Errorf("skips (-want +got):\n%s", diff)
			}
			if got.Deadlock != c.dead || got.Startable != c.go_ {
				t.Errorf("deadlock = %v, startable = %v, want %v, %v", got.Deadlock, got.Startable, c.dead, c.go_)
			}
		})
	}
}
