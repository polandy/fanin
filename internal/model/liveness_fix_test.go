package model

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// see SCENARIOS WD-27
func TestEvaluateRedPR(t *testing.T) {
	lim := Limits{Active: 1, Parked: 2}
	ready := []Task{{ID: "a2", Shape: ShapePR}}
	red := OpenPR{Task: "a1", PR: 7, Class: ClassActive, RedGate: true}
	cases := []struct {
		name  string
		pr    OpenPR
		tasks []Task
		dead  bool
	}{
		{name: "WD-27_red_active_pr_without_run_or_fix_is_a_deadlock", pr: red, dead: true},
		{name: "WD-27_a_running_run_keeps_the_red_pr_live", pr: OpenPR{Task: "a1", PR: 7, Class: ClassActive, RedGate: true, Running: true}},
		{name: "WD-27_a_driving_fix_keeps_the_red_pr_live", pr: red, tasks: []Task{{ID: "f1", FixLane: true, State: TaskRunning}}},
		{name: "WD-27_a_queued_fix_does_not_drive", pr: red, tasks: []Task{{ID: "f1", FixLane: true, State: TaskQueued}}, dead: true},
		{name: "WD-27_a_green_active_pr_stays_live", pr: OpenPR{Task: "a1", PR: 7, Class: ClassActive}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(LivenessInput{Ready: ready, Limits: lim, Open: []OpenPR{tc.pr}, Tasks: tc.tasks})
			if got.Deadlock != tc.dead {
				t.Errorf("Deadlock = %v, want %v", got.Deadlock, tc.dead)
			}
		})
	}
}

// see SCENARIOS WD-27
func TestEvaluateFixBlocked(t *testing.T) {
	ready := []Task{{ID: "f3", FixLane: true}}
	lane := map[TaskID]bool{"f3": true}
	stop := Hold{ID: "h1", Kind: HoldStop}
	cases := []struct {
		name string
		in   LivenessInput
		want []FixBlock
	}{
		{name: "WD-27_stop_hold", in: LivenessInput{Holds: []Hold{stop}},
			want: []FixBlock{{Task: "f3", Reason: FixBlockStopHold, Action: "fix the cause of hold h1 and run fanin hold lift"}}},
		{name: "WD-27_no_slot", in: LivenessInput{NoSlot: true, Busy: 3},
			want: []FixBlock{{Task: "f3", Reason: FixBlockNoSlot,
				Action: "cancel or finish a running task to free a slot, or raise max_parallel"}}},
		{name: "WD-27_store_unreadable", in: LivenessInput{LaneUnreadable: true},
			want: []FixBlock{{Task: "f3", Reason: FixBlockStoreUnreadable,
				Action: "fix the store (see the fanind log); the lane starts again by itself"}}},
		{name: "WD-27_behind_two_running_lane_tasks_is_no_block",
			in: LivenessInput{NoSlot: true, Holds: []Hold{stop}, LaneHolders: []TaskID{"f1", "f2"}}},
		{name: "WD-27_free_lane_is_no_block", in: LivenessInput{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.in.Ready, tc.in.FixLane, tc.in.LaneSlots = ready, lane, 2
			got := Evaluate(tc.in).FixBlocked
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("FixBlocked mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// see SCENARIOS CH-55, CH-56
func TestEvaluateFixDepth(t *testing.T) {
	ready := []Task{{ID: "g"}}
	base := LivenessInput{Ready: ready, FixLane: map[TaskID]bool{"g": true}, LaneSlots: 2, LaneHolders: []TaskID{"f1", "f2"}}
	t.Run("CH-55_a_fix_one_level_deep_waits_for_no_lane_slot", func(t *testing.T) {
		in := base
		in.FixDepth = map[TaskID]int{"g": 1}
		if got := Evaluate(in); !got.Startable || len(got.FixBlocked) != 0 {
			t.Errorf("Evaluate = %+v, want startable and no block", got)
		}
	})
	t.Run("CH-56_a_fix_of_a_fix_is_refused_with_the_reason_depth", func(t *testing.T) {
		in := base
		in.FixDepth = map[TaskID]int{"g": MaxFixDepth + 1}
		got := Evaluate(in)
		want := []FixBlock{{Task: "g", Reason: FixBlockDepth, Action: depthAction}}
		if diff := cmp.Diff(want, got.FixBlocked); diff != "" || got.Startable || !got.Deadlock {
			t.Errorf("FixBlocked mismatch (-want +got):\n%s\nstartable=%v deadlock=%v", diff, got.Startable, got.Deadlock)
		}
	})
	t.Run("CH-55_without_a_depth_the_lane_limit_holds", func(t *testing.T) {
		if got := Evaluate(base); got.Startable {
			t.Errorf("Startable = true, want the full lane to hold the task")
		}
	})
}
