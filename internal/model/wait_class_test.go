package model

import "testing"

func TestWaitClassOfEveryReason(t *testing.T) {
	want := map[WaitKind]WaitClass{
		WaitActivePR: WaitPlanned, WaitSlotsBusy: WaitPlanned, WaitFixLane: WaitPlanned, WaitPredecessor: WaitPlanned,
		WaitParkedCeiling: WaitStuck, WaitProjectPaused: WaitStuck, WaitHold: WaitStuck, WaitOwnerQuestion: WaitStuck,
		WaitDuplicate: WaitStuck, WaitModelQuota: WaitPlanned, WaitHost: WaitPlanned,
		WaitHostFull: WaitPlanned,
	}
	for _, k := range AllWaitKinds {
		t.Run("BR-9_wait_kind_"+string(k), func(t *testing.T) {
			got := k.Class()
			if got == "" {
				t.Fatalf("wait kind %q has no wait class: map it in waitKindClass to planned or stuck", k)
			}
			if w, ok := want[k]; !ok || got != w {
				t.Errorf("%q.Class() = %q, want %q (listed: %v)", k, got, w, ok)
			}
		})
	}
	if len(want) != len(AllWaitKinds) {
		t.Errorf("table lists %d kinds, AllWaitKinds has %d: a new reason needs a row", len(want), len(AllWaitKinds))
	}
}

func TestWaitClassOfEverySkipKind(t *testing.T) {
	want := map[SkipKind]WaitClass{SkipActivePR: WaitPlanned, SkipFixLane: WaitPlanned, SkipParkedCeiling: WaitStuck,
		SkipHold: WaitStuck, SkipHost: WaitPlanned, SkipHostFull: WaitPlanned}
	for _, k := range AllSkipKinds {
		t.Run("BR-9_skip_kind_"+string(k), func(t *testing.T) {
			if k.WaitKind() == "" || k.WaitKind().Class() == "" {
				t.Fatalf("skip kind %q has no wait kind or class: map it in skipKindWait", k)
			}
			if got := (Skip{Kind: k, Live: true}).WaitClass(); got != want[k] {
				t.Errorf("live %q skip = %q, want %q", k, got, want[k])
			}
			if got := (Skip{Kind: k}).WaitClass(); got != WaitStuck {
				t.Errorf("%q skip nothing drives = %q, want stuck", k, got)
			}
		})
	}
}

func TestWaitingOfClass(t *testing.T) {
	failed := Task{ID: "a1", Project: "p", State: TaskFailed}
	running := Task{ID: "a1", Project: "p", State: TaskRunning}
	cases := []struct {
		name string
		task Task
		in   func() WaitInput
		want WaitClass
	}{
		{"BR-9_predecessor_running_is_planned", queued("a2", "a1"), func() WaitInput { return waitIn(running, queued("a2", "a1")) }, WaitPlanned},
		{"BR-9_predecessor_failed_is_stuck", queued("a2", "a1"), func() WaitInput { return waitIn(failed, queued("a2", "a1")) }, WaitStuck},
		{"BR-9_predecessor_canceled_is_stuck", queued("a2", "a1"), func() WaitInput { return waitIn(queued("a2", "a1")) }, WaitStuck},
		{"BR-9_predecessor_behind_a_hold_is_stuck", queued("a2", "a1"), func() WaitInput {
			in := waitIn(queued("a1"), queued("a2", "a1"))
			in.Skips["a1"] = Skip{Kind: SkipHold, Live: true}
			return in
		}, WaitStuck},
		{"BR-9_active_pr_with_a_driver_is_planned", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Live: true, Wait: OpenPR{Task: "a1", PR: 7}}
			return in
		}, WaitPlanned},
		{"BR-9_active_pr_without_a_driver_is_stuck", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Wait: OpenPR{Task: "a1", PR: 7}}
			return in
		}, WaitStuck},
		{"BR-21_CH-112_behind_the_reservation_of_an_owner_waiting_holder_is_stuck", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Live: true, Serial: true, Reserved: "src/a.go",
				Wait: OpenPR{Task: "a1", PR: 7, AwaitsOwner: true}}
			return in
		}, WaitStuck},
		{"BR-21_behind_a_holder_that_waits_for_the_owner_is_stuck", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Live: true, Serial: true, Lane: "ui",
				Wait: OpenPR{Task: "a1", PR: 7, AwaitsOwner: true}}
			return in
		}, WaitStuck},
		{"BR-21_behind_a_lane_holder_that_merges_by_itself_is_planned", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Live: true, Serial: true, Lane: "ui", Wait: OpenPR{Task: "a1", PR: 7}}
			return in
		}, WaitPlanned},
		{"BR-9_slots_busy_is_planned", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Slots = 2
			return in
		}, WaitPlanned},
		{"BR-9_open_question_is_stuck", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Asked["a2"] = true
			return in
		}, WaitStuck},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, ok := WaitingOf(c.task, c.in())
			if !ok || w.Class != c.want {
				t.Errorf("WaitingOf = %+v, %v, want class %q", w, ok, c.want)
			}
		})
	}
}
