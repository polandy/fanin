package model

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const (
	crossHome  = "quill"
	crossOther = "fanin"
	crossThird = "harbor"
	crossWaits = "it waits for b0"
	crossAsks  = "it waits for your answer"
	crossShort = "after b1 (fanin)"
)

// crossTask is a queued task of project quill.
func crossTask(id TaskID, after ...TaskID) Task {
	return Task{ID: id, Project: crossHome, State: TaskQueued, After: after}
}

// crossIn is an input whose tasks are open and whose foreign task b1 of project fanin is f.
func crossIn(f ForeignTask, tasks ...Task) WaitInput {
	in := waitIn(tasks...)
	f.Project = crossOther
	in.Foreign = map[TaskID]ForeignTask{"b1": f}
	return in
}

// see SCENARIOS XP-10
func TestXP_10_each_state_of_the_other_projects_task_gives_its_sentence_and_class(t *testing.T) {
	until := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name     string
		foreign  ForeignTask
		verified bool
		state    string
		class    WaitClass
	}{
		{"queued", ForeignTask{State: TaskQueued}, false, "in the queue", WaitPlanned},
		{"waits_in_its_project", ForeignTask{State: TaskQueued, WaitsFor: "b0"}, false, crossWaits, WaitPlanned},
		{"waits_with_its_own_project_named", ForeignTask{State: TaskQueued, WaitsFor: "b0", WaitsForProject: crossOther}, false,
			crossWaits, WaitPlanned},
		{"waits_in_a_third_project", ForeignTask{State: TaskQueued, WaitsFor: "h1", WaitsForProject: crossThird}, false,
			"it waits for h1 in harbor", WaitPlanned},
		{"project_paused", ForeignTask{State: TaskQueued, ProjectPaused: true}, false, "fanin is paused", WaitStuck},
		{"project_paused_with_an_end", ForeignTask{State: TaskQueued, ProjectPaused: true, PausedUntil: until}, false,
			"fanin is paused", WaitPlanned},
		{"a_wait_goes_before_the_pause", ForeignTask{State: TaskQueued, ProjectPaused: true, WaitsFor: "b0"}, false,
			crossWaits, WaitPlanned},
		{"running", ForeignTask{State: TaskRunning}, false, "a worker is on it", WaitPlanned},
		{"running_in_a_paused_project", ForeignTask{State: TaskRunning, ProjectPaused: true}, false, "a worker is on it", WaitPlanned},
		{"gating", ForeignTask{State: TaskGating}, false, "in checks", WaitPlanned},
		{"gating_with_merges_stopped", ForeignTask{State: TaskGating, MergesStopped: true}, false,
			"in checks; merges of fanin are stopped", WaitStuck},
		{"merging", ForeignTask{State: TaskPostMerge}, false, "it is merging", WaitPlanned},
		{"needs_owner", ForeignTask{State: TaskNeedsOwner}, false, crossAsks, WaitStuck},
		{"running_and_asks", ForeignTask{State: TaskRunning, Asks: true}, false, crossAsks, WaitStuck},
		{"queued_and_asks", ForeignTask{State: TaskQueued, Asks: true, WaitsFor: "b0"}, false, crossAsks, WaitStuck},
		{"paused", ForeignTask{State: TaskPaused, Asks: true}, false, "it is paused", WaitStuck},
		{"failed", ForeignTask{State: TaskFailed, Asks: true}, false, "it failed", WaitStuck},
		{"backlog", ForeignTask{State: TaskBacklog, Backlog: true}, false, "it is in the backlog", WaitStuck},
		{"canceled", ForeignTask{State: TaskCanceled}, false, "it was cancelled", WaitStuck},
		{"verified_not_passed", ForeignTask{State: TaskDone, Hook: HookUnknown}, true,
			"merged, its check after the merge has not passed", WaitPlanned},
		{"verified_failed", ForeignTask{State: TaskDone, Hook: HookFailed}, true,
			"merged, but its check after the merge failed", WaitStuck},
	} {
		t.Run("XP-10_"+c.name, func(t *testing.T) {
			a1 := crossTask("a1", "b1")
			in := crossIn(c.foreign, a1)
			if c.verified {
				a1.AfterVerified = []TaskID{"b1"}
				in.Done["b1"], in.Hooks = true, map[TaskID]HookOutcome{"b1": c.foreign.Hook}
			}
			got, ok := WaitingOf(a1, in)
			want := Waiting{Kind: WaitPredecessor, Class: c.class, Root: "b1", RootProject: crossOther,
				Short: crossShort, Text: "waits for b1 in fanin: " + c.state}
			if d := cmp.Diff(want, got); !ok || d != "" {
				t.Errorf("WaitingOf = %v (-want +got):\n%s", ok, d)
			}
		})
	}
}

// see SCENARIOS XP-11
func TestXP_11_one_further_hop_is_named_a_second_is_not(t *testing.T) {
	a2 := crossTask("a2", "a1")
	in := crossIn(ForeignTask{State: TaskQueued, WaitsFor: "h1", WaitsForProject: crossThird}, crossTask("a1", "b1"), a2)
	in.Foreign["h1"] = ForeignTask{Project: crossThird, State: TaskQueued, WaitsFor: "h0"}
	got, ok := WaitingOf(a2, in)
	if want := "waits for b1 in fanin: it waits for h1 in harbor"; !ok || got.Text != want || got.Root != "b1" {
		t.Errorf("WaitingOf = %+v, %v; want root b1 and text %q", got, ok, want)
	}
}

// see SCENARIOS XP-12
func TestXP_12_the_waiting_projects_pause_is_not_applied_to_the_other_projects_task(t *testing.T) {
	a1, a2 := crossTask("a1", "b1"), crossTask("a2")
	in := crossIn(ForeignTask{State: TaskQueued}, a1, a2)
	in.Paused, in.Slots = true, in.MaxParallel
	got, ok := WaitingOf(a1, in)
	if want := "waits for b1 in fanin: in the queue"; !ok || got.Text != want || got.Class != WaitPlanned {
		t.Errorf("WaitingOf(a1) = %+v, %v; want planned with text %q", got, ok, want)
	}
	if got, ok := WaitingOf(a2, in); !ok || got.Kind != WaitProjectPaused {
		t.Errorf("WaitingOf(a2) = %+v, %v; want the pause of its own project", got, ok)
	}
}

// see SCENARIOS XP-13
func TestXP_13_a_circle_is_named_with_its_path(t *testing.T) {
	for _, c := range []struct {
		name    string
		tasks   []Task
		foreign ForeignTask
		root    TaskID
		project string
		short   string
		path    string
	}{
		{"inside_one_project", []Task{crossTask("a1", "a2"), crossTask("a2", "a1")}, ForeignTask{}, "a2", "",
			"after a2", "a1 -> a2 -> a1"},
		{"on_itself", []Task{crossTask("a1", "a1")}, ForeignTask{}, "a1", "", "after a1", "a1 -> a1"},
		{"entered_from_outside", []Task{crossTask("a1", "a2"), crossTask("a2", "a3"), crossTask("a3", "a2")}, ForeignTask{},
			"a3", "", "after a3", "a2 -> a3 -> a2"},
		{"through_another_project", []Task{crossTask("a1", "b1")},
			ForeignTask{State: TaskQueued, WaitsFor: "a1", WaitsForProject: crossHome}, "b1", crossOther,
			crossShort, "a1 -> b1 -> a1"},
		{"the_other_task_on_itself", []Task{crossTask("a1", "b1")}, ForeignTask{State: TaskQueued, WaitsFor: "b1"},
			"b1", crossOther, crossShort, "b1 -> b1"},
	} {
		t.Run("XP-13_"+c.name, func(t *testing.T) {
			got, ok := WaitingOf(c.tasks[0], crossIn(c.foreign, c.tasks...))
			want := Waiting{Kind: WaitPredecessor, Class: WaitStuck, Root: c.root, RootProject: c.project, Short: c.short,
				Text: "waits in a circle: " + c.path + "; remove one of these waits"}
			if d := cmp.Diff(want, got); !ok || d != "" {
				t.Errorf("WaitingOf = %v (-want +got):\n%s", ok, d)
			}
		})
	}
}
