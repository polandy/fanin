package model

import "testing"

// see SCENARIOS CH-79
func TestAdmitStackPartners(t *testing.T) {
	serial := Limits{Active: 2, Parked: 2, Serial: true, Slots: 2}
	a1 := OpenPR{Task: "a1", PR: 42, Class: ClassActive}
	a2 := OpenPR{Task: "a2", Class: ClassActive, StackOn: "a1"}
	cases := []struct {
		name string
		task TaskID
		prs  []OpenPR
		want bool
	}{
		{"CH-79_the_predecessor_holds_back_a_task_without_the_relation", "a2", []OpenPR{a1}, false},
		{"CH-79_the_predecessor_does_not_hold_back_the_starting_one", "a2", WithoutHolder([]OpenPR{a1}, "a1"), true},
		{"CH-79_the_stacked_task_does_not_hold_back_the_predecessors_fix_run", "a1", []OpenPR{a1, a2}, true},
		{"CH-79_the_predecessor_does_not_hold_back_the_stacked_tasks_next_run", "a2", []OpenPR{a1, a2}, true},
		{"CH-79_a_third_task_waits_for_both", "a3", []OpenPR{a1, a2}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Admit(Task{ID: c.task, Shape: ShapePR}, c.prs, serial, false); got.Admit != c.want {
				t.Errorf("Admit = %+v, want %v", got, c.want)
			}
		})
	}
}

// see SCENARIOS CH-78
func TestRunStackText(t *testing.T) {
	const short, next = "abc", "def"
	for name, c := range map[string]struct {
		st   RunStack
		want string
	}{
		"CH-78_in_sync":      {RunStack{On: "a1", Synced: "abc1234def", Head: "abc1234def"}, "stacked on a1, in sync with abc1234"},
		"CH-78_a_short_head": {RunStack{On: "a1", Synced: short, Head: short}, "stacked on a1, in sync with abc"},
		"CH-78_behind":       {RunStack{On: "a1", Synced: short, Head: next}, "behind a1"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := c.st.Text(); got != c.want {
				t.Errorf("Text = %q, want %q", got, c.want)
			}
		})
	}
}
