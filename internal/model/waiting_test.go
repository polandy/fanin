package model

import (
	"strings"
	"testing"
)

// waitIn builds the input of WaitingOf over tasks; every task is open unless its ID is in done.
func waitIn(tasks ...Task) WaitInput {
	in := WaitInput{Open: map[TaskID]Task{}, Done: map[TaskID]bool{}, Skips: map[TaskID]Skip{},
		Asked: map[TaskID]bool{}, Slots: 0, MaxParallel: 2, ActiveLimit: 1}
	for _, t := range tasks {
		in.Open[t.ID] = t
	}
	return in
}

func queued(id TaskID, after ...TaskID) Task {
	return Task{ID: id, Project: "p", State: TaskQueued, After: after}
}

func TestWaitingOfKinds(t *testing.T) {
	cases := []struct {
		name string
		task Task
		in   func() WaitInput
		kind WaitKind
		text string
	}{
		{"UI-R15_active_pr", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Detail: "waits (active PR #159 of a1)", Wait: OpenPR{Task: "a1", PR: 159}}
			return in
		}, WaitActivePR, "waits on open PR #159 of a1: one open PR per project"},
		{"WD-13_active_pr_holder_with_an_open_question", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Asked["a1"] = true
			in.Skips["a2"] = Skip{Kind: SkipActivePR, Detail: "waits (active PR #159 of a1)", Wait: OpenPR{Task: "a1", PR: 159}}
			return in
		}, WaitActivePR, "waits on open PR #159 of a1: one open PR per project; a1 has an open owner question, answer it to unblock"},
		{"UI-R15_parked_ceiling", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipParkedCeiling, Detail: "waits (parked ceiling reached)"}
			return in
		}, WaitParkedCeiling, "waits (parked ceiling reached)"},
		{"UI-R15_project_paused", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Paused = true
			return in
		}, WaitProjectPaused, "project paused: resume it to start queued tasks"},
		{"UI-R15_hold", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Skips["a2"] = Skip{Kind: SkipHold, Detail: "held (stop h1): main is red"}
			return in
		}, WaitHold, "held (stop h1): main is red"},
		{"UI-R15_slots_busy", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Slots = 2
			return in
		}, WaitSlotsBusy, "all 2 slots busy: starts when a worker finishes"},
		{"UI-R15_predecessor", queued("a2", "a1"), func() WaitInput {
			return waitIn(Task{ID: "a1", Project: "p", State: TaskRunning}, queued("a2", "a1"))
		}, WaitPredecessor, "waits for a1, which is running"},
		{"UI-R15_owner_question", queued("a2"), func() WaitInput {
			in := waitIn(queued("a2"))
			in.Asked["a2"] = true
			return in
		}, WaitOwnerQuestion, waitsForAnswer},
		{"UI-R15_fix_lane", Task{ID: "f2", Project: "p", State: TaskQueued, FixLane: true}, func() WaitInput {
			in := waitIn(Task{ID: "f1", Project: "p", State: TaskRunning, FixLane: true},
				Task{ID: "f2", Project: "p", State: TaskQueued, FixLane: true})
			in.LaneHolders, in.LaneSlots = []TaskID{"f1"}, 1
			return in
		}, WaitFixLane, "waits for fix task f1: the fix lane runs one at a time"},
		{"FX-4_fix_lane_of_two_slots", Task{ID: "f3", Project: "p", State: TaskQueued, FixLane: true}, func() WaitInput {
			in := waitIn(Task{ID: "f2", Project: "p", State: TaskRunning, FixLane: true},
				Task{ID: "f1", Project: "p", State: TaskGating, FixLane: true},
				Task{ID: "f3", Project: "p", State: TaskQueued, FixLane: true})
			in.LaneHolders, in.LaneSlots = []TaskID{"f2", "f1"}, 2
			return in
		}, WaitFixLane, "waits for fix task f1: all 2 fix lane slots are taken"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, ok := WaitingOf(c.task, c.in())
			if !ok || w.Kind != c.kind || w.Text != c.text || w.Short == "" {
				t.Errorf("WaitingOf = %+v, %v; want kind %q text %q and a short text", w, ok, c.kind, c.text)
			}
		})
	}
}

func TestWaitingOfNoReason(t *testing.T) {
	if w, ok := WaitingOf(queued("a2"), waitIn(queued("a2"))); ok {
		t.Errorf("UI-R15_a_startable_task_has_no_reason: WaitingOf = %+v", w)
	}
	if w, ok := WaitingOf(Task{ID: "a2", State: TaskRunning}, waitIn()); ok {
		t.Errorf("UI-R15_a_started_task_has_no_reason: WaitingOf = %+v", w)
	}
	// FX-4: two resumed lane tasks hold no slot, so neither names the other as its holder.
	f1 := Task{ID: "f1", Project: "p", State: TaskQueued, FixLane: true}
	f2 := Task{ID: "f2", Project: "p", State: TaskQueued, FixLane: true}
	in := waitIn(f1, f2)
	in.LaneSlots = 1
	for _, f := range []Task{f1, f2} {
		if w, ok := WaitingOf(f, in); ok {
			t.Errorf("FX-4_a_resumed_lane_task_without_a_slot_waits_on_no_one: WaitingOf(%s) = %+v", f.ID, w)
		}
	}
	in.LaneHolders = []TaskID{"f1"}
	if w, ok := WaitingOf(f1, in); ok {
		t.Errorf("FX-4_a_holder_does_not_wait_on_its_own_slot: WaitingOf = %+v", w)
	}
}

func TestWaitingOfChainRoot(t *testing.T) {
	a1, a2, a3 := queued("a1"), queued("a2", "a1"), queued("a3", "a2")
	in := waitIn(a1, a2, a3)
	in.Skips["a1"] = Skip{Kind: SkipActivePR, Detail: "waits (active PR #159 of z1)", Wait: OpenPR{Task: "z1", PR: 159}}
	w, ok := WaitingOf(a3, in)
	want := "waits for a1, which waits on open PR #159 of z1: one open PR per project"
	if !ok || w.Kind != WaitPredecessor || w.Root != "a1" || w.Text != want {
		t.Errorf("UI-R15_chain_member_names_its_root: WaitingOf = %+v, %v; want root a1 and text %q", w, ok, want)
	}
	if !strings.Contains(w.Short, "a1") {
		t.Errorf("UI-R15_chain_member_names_its_root: short %q lacks the root", w.Short)
	}
}

func TestWaitingOfDeadPredecessor(t *testing.T) {
	in := waitIn(Task{ID: "a1", Project: "p", State: TaskFailed}, queued("a2", "a1"))
	w, ok := WaitingOf(queued("a2", "a1"), in)
	if !ok || w.Kind != WaitPredecessor || w.Text != "waits for a1, which failed" {
		t.Errorf("UI-R15_predecessor_failed: WaitingOf = %+v, %v", w, ok)
	}
}

func TestWaitingOfChainCycleTerminates(t *testing.T) {
	in := waitIn(queued("a1", "a2"), queued("a2", "a1"))
	if _, ok := WaitingOf(queued("a1", "a2"), in); !ok {
		t.Error("UI-R15_a_cycle_still_names_a_reason: no reason")
	}
}

func TestWhyNothingStarts(t *testing.T) {
	pr := Waiting{Kind: WaitActivePR, Text: "waits on open PR #159 of a1: one open PR per project"}
	cases := []struct {
		name    string
		ready   []Waiting
		started bool
		want    string
	}{
		{"UI-R15_project_line_names_the_reason", []Waiting{pr}, false,
			"1 ready task waits, none starts: waits on open PR #159 of a1: one open PR per project"},
		{"UI-R15_project_line_counts_ready_tasks", []Waiting{pr, pr}, false,
			"2 ready tasks wait, none starts: waits on open PR #159 of a1: one open PR per project"},
		{"LD-17_project_line_of_a_host_wait", []Waiting{{Kind: WaitHostFull, Text: "waits: host A lacks docker"}}, false,
			"1 ready task waits, none starts: host A lacks docker"},
		{"UI-R15_project_line_is_empty_with_a_worker", []Waiting{pr}, true, ""},
		{"UI-R15_project_line_is_empty_without_ready_tasks", nil, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := WhyNothingStarts(c.ready, c.started); got != c.want {
				t.Errorf("WhyNothingStarts = %q, want %q", got, c.want)
			}
		})
	}
}
