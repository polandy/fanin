package model

import (
	"errors"
	"testing"
)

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

// see SCENARIOS CH-77: which parked holder waits on the owner and frees its lane.
func TestAwaitsOwner(t *testing.T) {
	verdict := func(v Verdict) Event {
		detail, attrs, err := GateVerdict{State: v, PR: 7, Summary: "ci"}.Record()
		if err != nil {
			t.Fatal(err)
		}
		return Event{Seq: 1, Type: EventGateVerdict, Detail: detail, Attrs: attrs}
	}
	retryable := Event{Seq: 1, Type: EventTaskState, Attrs: Attrs{AttrRetryable: AttrTrue}}
	malformed := Event{Seq: 1, Type: EventGateVerdict, Detail: "garbage"}
	givenUp := Event{Seq: 1, Type: EventTaskState, Attrs: Attrs{AttrMergeGivenUp: AttrTrue}}
	garbled := Event{Seq: 1, Type: EventTaskState, Attrs: Attrs{AttrMergeGivenUp: "maybe"}}
	for _, c := range []struct {
		name string
		in   OwnerWait
		want bool
		err  error
	}{
		{name: "paused_without_a_verdict", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner}, want: true},
		{name: "paused_red", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner, Verdict: verdict(VerdictRed)}, want: true},
		{name: "paused_pending", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner, Verdict: verdict(VerdictPending)},
			want: true},
		{name: "paused_green", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner, Verdict: verdict(VerdictGreen)}},
		{name: "paused_retryable", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner, LastState: retryable}},
		{name: "paused_on_a_fix", in: OwnerWait{State: TaskPaused, Unpark: UnparkFix}},
		{name: "paused_on_a_hold", in: OwnerWait{State: TaskPaused, Unpark: UnparkHold}},
		{name: "paused_unreadable", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner, Verdict: malformed},
			err: ErrMalformedVerdict},
		{name: "needs_owner_red", in: OwnerWait{State: TaskNeedsOwner, Unpark: UnparkOwner, Verdict: verdict(VerdictRed)},
			want: true},
		{name: "needs_owner_green", in: OwnerWait{State: TaskNeedsOwner, Unpark: UnparkOwner,
			Verdict: verdict(VerdictGreen)}},
		{name: "needs_owner_green_given_up", in: OwnerWait{State: TaskNeedsOwner, Unpark: UnparkOwner, LastState: givenUp,
			Verdict: verdict(VerdictGreen)}, want: true},
		{name: "needs_owner_given_up_unreadable_verdict", in: OwnerWait{State: TaskNeedsOwner, Unpark: UnparkOwner,
			LastState: givenUp, Verdict: malformed}, err: ErrMalformedVerdict},
		{name: "needs_owner_unreadable_attribute", in: OwnerWait{State: TaskNeedsOwner, Unpark: UnparkOwner,
			LastState: garbled, Verdict: verdict(VerdictRed)}, err: ErrInvalidAttrs},
		{name: "paused_green_given_up", in: OwnerWait{State: TaskPaused, Unpark: UnparkOwner, LastState: givenUp,
			Verdict: verdict(VerdictGreen)}},
		{name: "failed", in: OwnerWait{State: TaskFailed, Unpark: UnparkOwner}},
	} {
		t.Run("CH-77_"+c.name, func(t *testing.T) {
			got, err := AwaitsOwner(c.in)
			if got != c.want || !errors.Is(err, c.err) {
				t.Errorf("AwaitsOwner = %v, %v; want %v, %v", got, err, c.want, c.err)
			}
		})
	}
}

// see SCENARIOS CH-38: what unparks a parked task.
func TestUnparkOf(t *testing.T) {
	const test, check = "internal/x/x_test.go", HoldCheckKey + "lint"
	for _, c := range []struct {
		name           string
		held, undriven bool
		waits          []string
		want           Unpark
	}{
		{name: "nothing_else_is_the_owner", want: UnparkOwner},
		{name: "a_merge_hold", held: true, undriven: true, want: UnparkHold},
		{name: "undriven_goes_before_a_wait", undriven: true, waits: []string{test}, want: UnparkOwner},
		{name: "base_checks_only", waits: []string{check}, want: UnparkHold},
		{name: "a_test_beside_a_check", waits: []string{check, test}, want: UnparkFix},
	} {
		t.Run("CH-38_"+c.name, func(t *testing.T) {
			if got := UnparkOf(c.held, c.undriven, c.waits); got != c.want {
				t.Errorf("UnparkOf = %s, want %s", got, c.want)
			}
		})
	}
}

// see SCENARIOS CH-77: a resumed holder waits for its lane, but never on another waiting holder.
func TestAdmitResumedHolder(t *testing.T) {
	self := OpenPR{Task: "a", PR: 7, Class: ClassActive, Lane: laneUI, Queued: true}
	parked := func(id TaskID) OpenPR {
		return OpenPR{Task: id, Class: ClassParked, Unpark: UnparkOwner, AwaitsOwner: true, Lane: laneUI}
	}
	for _, c := range []struct {
		name string
		prs  []OpenPR
		wait TaskID
	}{
		{name: "alone_it_starts"},
		{name: "it_waits_on_the_lanes_running_task", prs: []OpenPR{{Task: "c", Class: ClassActive, Lane: laneUI}}, wait: "c"},
		{name: "another_lane_never_counts", prs: []OpenPR{{Task: "c", Class: ClassActive, Lane: laneBackend}}},
		{name: "a_fix_lane_holder_never_counts",
			prs: []OpenPR{{Task: "f", Class: ClassActive, Lane: laneUI, FixLane: true}}},
		{name: "two_resumed_holders_never_wait_on_each_other",
			prs: []OpenPR{{Task: "c", Class: ClassActive, Lane: laneUI, Queued: true}}},
		{name: "owner_waits_above_max_parked_prs_never_hold_it", prs: []OpenPR{parked("c"), parked("d"), parked("e")}},
	} {
		t.Run("CH-77_"+c.name, func(t *testing.T) {
			got := Admit(Task{ID: "a", Shape: ShapePR, Lane: laneUI}, append([]OpenPR{self}, c.prs...), lanesLimits, false)
			if got.Admit != (c.wait == "") || got.Wait.Task != c.wait {
				t.Errorf("Admit = %+v, want a wait on %q", got, c.wait)
			}
		})
	}
	t.Run("CH-77_a_new_task_waits_on_a_queued_holder", func(t *testing.T) {
		if got := Admit(Task{ID: "b", Shape: ShapePR, Lane: laneUI}, []OpenPR{self}, lanesLimits, false); got.Admit {
			t.Errorf("Admit = %+v, want b to wait on a", got)
		}
	})
}
