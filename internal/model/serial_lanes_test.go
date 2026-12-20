package model

import "testing"

// The lanes the lane tests share.
const (
	laneUI      = "ui"
	laneBackend = "backend"
)

// lanesLimits is a serial_parallel lanes project with a ui lane and the default lane backend.
var lanesLimits = Limits{Active: 2, Parked: 2, Serial: true, Slots: 2, Lanes: []string{laneUI, laneBackend},
	DefaultLane: laneBackend}

// see SCENARIOS CH-64, CH-69: one task per lane holds a serial_parallel lanes project; other lanes' holders never
// count against it.
func TestAdmitSerialLanes(t *testing.T) {
	holder := func(id TaskID, lane string) OpenPR { return OpenPR{Task: id, Class: ClassActive, Lane: lane} }
	task := func(lane string) Task { return Task{ID: "b", Shape: ShapePR, Lane: lane} }
	cases := []struct {
		name    string
		task    Task
		prs     []OpenPR
		lim     Limits
		admit   bool
		wait    TaskID
		lane    string
		holders int
	}{
		{name: "CH-64_a_backend_task_starts_beside_a_ui_holder", task: task(laneBackend),
			prs: []OpenPR{holder("a", laneUI)}, lim: lanesLimits, admit: true},
		{name: "CH-64_a_ui_task_starts_beside_a_backend_holder", task: task(laneUI),
			prs: []OpenPR{holder("a", laneBackend)}, lim: lanesLimits, admit: true},
		{name: "CH-64_a_second_ui_task_waits_on_the_ui_holder", task: task(laneUI),
			prs: []OpenPR{holder("a", laneUI)}, lim: lanesLimits, wait: "a", lane: laneUI},
		{name: "CH-64_a_parked_open_pr_holds_its_lane", task: task(laneUI),
			prs: []OpenPR{{Task: "a", PR: 7, Class: ClassParked, Unpark: UnparkOwner, Lane: laneUI}}, lim: lanesLimits,
			wait: "a", lane: laneUI},
		{name: "CH-64_both_lanes_held_refuse_either", task: task(laneBackend),
			prs: []OpenPR{holder("a", laneUI), holder("c", laneBackend)}, lim: lanesLimits, wait: "c", lane: laneBackend},
		{name: "CH-64_a_task_without_a_lane_is_in_the_default_lane", task: task(""),
			prs: []OpenPR{holder("a", laneBackend)}, lim: lanesLimits, wait: "a", lane: laneBackend},
		{name: "CH-64_an_unknown_lane_is_the_default_lane", task: task("gone"),
			prs: []OpenPR{holder("a", "")}, lim: lanesLimits, wait: "a", lane: laneBackend},
		{name: "CH-64_a_fix_lane_holder_holds_no_lane", task: task(laneBackend),
			prs: []OpenPR{{Task: "f", Class: ClassActive, Lane: laneBackend, FixLane: true}, holder("a", laneUI)},
			lim: lanesLimits, admit: true},
		{name: "CH-69_holders_of_another_lane_never_fill_a_free_lane", task: task(laneUI),
			prs: []OpenPR{holder("a", laneBackend), holder("c", laneBackend)}, lim: lanesLimits, admit: true},
		{name: "CH-69_five_gating_backend_holders_leave_the_ui_lane_free", task: task(laneUI),
			prs: []OpenPR{holder("a", laneBackend), holder("c", laneBackend), holder("d", laneBackend),
				holder("e", laneBackend), holder("f", laneBackend)}, lim: lanesLimits, admit: true},
		{name: "CH-69_a_backend_task_waits_on_its_own_lane_not_the_count", task: task(laneBackend),
			prs: []OpenPR{holder("a", laneUI), holder("c", laneBackend), holder("d", laneBackend)}, lim: lanesLimits,
			wait: "c", lane: laneBackend},
		{name: "CH-69_without_lanes_max_parallel_disjoint_holders_refuse", task: Task{ID: "b", Shape: ShapePR,
			Lane: laneUI, AllowedPaths: []string{"b/**"}},
			prs: []OpenPR{{Task: "a", Class: ClassActive, Paths: []string{"a/**"}},
				{Task: "c", Class: ClassActive, Paths: []string{"c/**"}}},
			lim: Limits{Active: 2, Parked: 2, Serial: true, Disjoint: true, Slots: 2,
				Overlap: func(a, b []string) bool { return a[0] == b[0] }}, wait: "a", holders: 2},
		{name: "CH-64_paths_never_matter_under_lanes",
			task: Task{ID: "b", Shape: ShapePR, Lane: laneBackend, AllowedPaths: []string{pathDocs}},
			prs:  []OpenPR{{Task: "a", Class: ClassActive, Lane: laneUI, Paths: []string{pathDocs}}}, lim: lanesLimits,
			admit: true},
		{name: "CH-64_the_holders_continuation_starts", task: Task{ID: "a", Shape: ShapePR, Lane: laneUI},
			prs: []OpenPR{holder("a", laneUI)}, lim: lanesLimits, admit: true},
		{name: "CH-64_without_lanes_the_serial_rule_holds", task: task(laneBackend),
			prs: []OpenPR{holder("a", laneUI)}, lim: Limits{Active: 2, Parked: 2, Serial: true, Slots: 2}, wait: "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Admit(c.task, c.prs, c.lim, false)
			if got.Admit != c.admit {
				t.Fatalf("Admit = %+v, want admit %v", got, c.admit)
			}
			if c.admit {
				return
			}
			if !got.Serial || got.Wait.Task != c.wait || got.Lane != c.lane || got.Holders != c.holders {
				t.Errorf("Admit = %+v, want serial wait on %s, lane %q, holders %d", got, c.wait, c.lane, c.holders)
			}
		})
	}
	t.Run("CH-64_the_fix_lane_task_stays_exempt", func(t *testing.T) {
		if got := Admit(task(laneUI), []OpenPR{holder("a", laneUI)}, lanesLimits, true); !got.Admit {
			t.Errorf("Admit = %+v, want the fix lane admitted", got)
		}
	})
}

// see SCENARIOS CH-64: a task whose lane is busy shows "waits on <task>: lane <name> busy" in the reason and the
// queue view's waiting line.
func TestSerialLanesWaiting(t *testing.T) {
	prs := []OpenPR{{Task: "a", Class: ClassActive, Lane: laneUI}}
	const want = "waits on a: lane ui busy"
	if got := Admit(Task{ID: "b", Shape: ShapePR, Lane: laneUI}, prs, lanesLimits, false).Reason(); got != want {
		t.Errorf("Reason = %q, want %q", got, want)
	}
	v := Evaluate(LivenessInput{Ready: []Task{{ID: "b", Shape: ShapePR, State: TaskQueued, Lane: laneUI}}, Open: prs,
		Limits: lanesLimits})
	if len(v.Skips) != 1 || v.Skips[0].Lane != laneUI {
		t.Fatalf("skips = %+v, want one in lane ui", v.Skips)
	}
	w, ok := WaitingOf(Task{ID: "b", State: TaskQueued}, WaitInput{Skips: map[TaskID]Skip{"b": v.Skips[0]}, ActiveLimit: 2})
	if !ok || w.Kind != WaitActivePR || w.Short != "lane ui busy" || w.Text != want {
		t.Errorf("waiting = %+v, want short %q, text %q", w, "lane ui busy", want)
	}
	t.Run("CH-64_a_waiting_ui_task_never_blocks_a_backend_task", func(t *testing.T) {
		v := Evaluate(LivenessInput{Ready: []Task{{ID: "b", Shape: ShapePR, State: TaskQueued, Lane: laneUI},
			{ID: "c", Shape: ShapePR, State: TaskQueued, Lane: laneBackend}}, Open: prs, Limits: lanesLimits})
		if len(v.Skips) != 1 || v.Skips[0].Task != "b" {
			t.Errorf("skips = %+v, want only b skipped", v.Skips)
		}
	})
}
