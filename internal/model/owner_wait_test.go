package model

import (
	"errors"
	"testing"
)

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
