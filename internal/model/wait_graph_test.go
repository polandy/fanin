package model

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// The tasks of the graphs, named by project and number.
const (
	wgF1, wgF2                         = "fanin-1", "fanin-2"
	wgQ1, wgQ2, wgQ3, wgQ7             = "quill-1", "quill-2", "quill-3", "quill-7"
	wgH1, wgH2, wgH5, wgH6, wgH7, wgH8 = "harbor-1", "harbor-2", "harbor-5", "harbor-6", "harbor-7", "harbor-8"
)

// see SCENARIOS XP-20
func TestXP_20_a_circle_through_three_projects_is_found_with_its_path(t *testing.T) {
	g := WaitGraph{Waits: map[TaskID][]TaskID{
		wgF1: {"fanin-9", wgQ1},
		wgQ1: {wgH1},
		wgH1: {wgF1},
		wgH5: {wgH6},
		wgH6: {wgH5, wgH7},
		wgH7: {wgH8},
		wgH8: {wgH6},
		wgQ7: {wgH5},
	}}
	for _, c := range []struct {
		name string
		from []TaskID
		want []TaskID
	}{
		{"three_projects", []TaskID{wgF1}, []TaskID{wgF1, wgQ1, wgH1, wgF1}},
		{"behind_the_given_task", []TaskID{wgQ7}, []TaskID{wgH5, wgH6, wgH5}},
		{"through_a_given_task_before_one_behind_it", []TaskID{wgH7}, []TaskID{wgH7, wgH8, wgH6, wgH7}},
		{"through_a_later_given_task_first", []TaskID{wgQ7, wgF1}, []TaskID{wgF1, wgQ1, wgH1, wgF1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if d := cmp.Diff(c.want, g.Circle(c.from...)); d != "" {
				t.Errorf("Circle(%v) (-want +got):\n%s", c.from, d)
			}
		})
	}
}

// see SCENARIOS XP-21
func TestXP_21_a_chain_without_a_circle_gives_nil(t *testing.T) {
	g := WaitGraph{Waits: map[TaskID][]TaskID{wgF1: {wgQ1, wgH1}, wgQ1: {wgH1}, wgH1: {wgH2}}}
	if got := g.Circle(wgF1, wgQ1); got != nil {
		t.Errorf("Circle = %v; want nil", got)
	}
	closed := g.With(SetWaits{Task: wgH2, After: []TaskID{wgF1}})
	if d := cmp.Diff([]TaskID{wgH2, wgF1, wgQ1, wgH1, wgH2}, closed.Circle(wgH2)); d != "" {
		t.Errorf("Circle with the planned wait (-want +got):\n%s", d)
	}
	if got := g.Circle(wgH2); got != nil {
		t.Errorf("Circle = %v after With; want the graph itself unchanged", got)
	}
}

// see SCENARIOS XP-22
func TestXP_22_a_wait_on_a_superseded_task_is_followed_to_its_replacement(t *testing.T) {
	g := WaitGraph{
		Waits: map[TaskID][]TaskID{wgF1: {wgQ1}, wgQ3: {wgF1}},
		Replaced: map[TaskID]TaskID{wgQ1: wgQ2, wgQ2: wgQ3,
			wgH1: wgH2, wgH2: wgH1},
	}
	if d := cmp.Diff([]TaskID{wgF1, wgQ3, wgF1}, g.Circle(wgF1)); d != "" {
		t.Errorf("Circle through two replacements (-want +got):\n%s", d)
	}
	if d := cmp.Diff([]TaskID{wgQ3, wgF1, wgQ3}, g.Circle(wgQ1)); d != "" {
		t.Errorf("Circle from a superseded task (-want +got):\n%s", d)
	}
	loop := []TaskID{wgH1, wgH2, wgH1}
	if d := cmp.Diff(loop, g.Circle(wgH1)); d != "" {
		t.Errorf("a loop of replacements (-want +got):\n%s", d)
	}
	behind := g.With(SetWaits{Task: "harbor-9", After: []TaskID{wgH1}})
	if d := cmp.Diff(loop, behind.Circle("harbor-9")); d != "" {
		t.Errorf("a loop of replacements behind a wait (-want +got):\n%s", d)
	}
}

// see SCENARIOS XP-22
func TestXP_22_a_circle_behind_more_than_64_replacements_is_not_missed(t *testing.T) {
	g := WaitGraph{Waits: map[TaskID][]TaskID{wgQ1: {"old-0"}, "old-100": {wgQ1}},
		Replaced: map[TaskID]TaskID{}}
	for i := range 100 {
		g.Replaced[TaskID(fmt.Sprintf("old-%d", i))] = TaskID(fmt.Sprintf("old-%d", i+1))
	}
	if d := cmp.Diff([]TaskID{wgQ1, "old-64", "old-100", wgQ1}, g.Circle(wgQ1)); d != "" {
		t.Errorf("Circle (-want +got):\n%s", d)
	}
}

// see SCENARIOS XP-22a
func TestXP_22a_a_planned_replace_closes_a_circle_that_the_raw_ids_do_not_show(t *testing.T) {
	g := WaitGraph{Waits: map[TaskID][]TaskID{wgQ2: {"fanin-old"}, wgF2: {wgQ2}}}
	if got := g.Circle(wgF2, wgQ2); got != nil {
		t.Fatalf("Circle before the change = %v; want nil", got)
	}
	planned := g.With(Replace{Old: "fanin-old", New: wgF2})
	if d := cmp.Diff([]TaskID{wgF2, wgQ2, wgF2}, planned.Circle(wgF2)); d != "" {
		t.Errorf("Circle (-want +got):\n%s", d)
	}
	if len(g.Replaced) != 0 {
		t.Errorf("Replaced = %v; want the graph itself unchanged", g.Replaced)
	}
}
