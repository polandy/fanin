package model

import (
	"slices"
	"testing"
)

const (
	predID    = "fanin-359"
	predTitle = "feat(tui): skeleton"
)

func TestNamedPredecessors(t *testing.T) {
	tasks := []Task{
		{ID: predID, Title: predTitle, State: TaskRunning},
		{ID: "fanin-300", Title: "feat(tui): old skeleton", State: TaskDone},
		{ID: "fanin-3590", Title: "chore: unrelated work", State: TaskQueued},
	}
	for _, c := range []struct {
		name, text string
		want       []TaskID
	}{
		{"IN-6_needs_slice_with_the_title_in_parens", "Needs slice 1 (feat(tui): skeleton) on main.", []TaskID{predID}},
		{"IN-6_after_a_task_id", "Do this after " + predID + " is merged", []TaskID{predID}},
		{"IN-6_an_id_is_matched_whole", "after fanin-35", nil},
		{"IN-6_a_done_predecessor_is_no_wait", "Needs fanin-300 on main", nil},
		{"IN-6_a_short_vague_phrase_matches_nothing", "run it after the merge", nil},
		{"IN-6_no_keyword_no_match", "the tui skeleton: feat(tui): skeleton is nice", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []TaskID
			for _, p := range NamedPredecessors(c.text, tasks) {
				got = append(got, p.ID)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("NamedPredecessors(%q) = %v, want %v", c.text, got, c.want)
			}
		})
	}
}
