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
		{ID: "fanin-400", Title: "fix(sched): log the reason on every gate poll", State: TaskQueued},
		{ID: "fanin-3590", Title: "chore: unrelated work", State: TaskQueued},
		{ID: "fanin-500", Title: "attachments", State: TaskQueued},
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
		{"IN-6_prose_after_a_trigger_word_is_no_title_fragment", "It requires every gate.Reader wrapper in internal/sched to log.", nil},
		{"IN-6_a_dot_inside_a_word_does_not_end_the_phrase", "after go.mod and feat(tui): skeleton is merged", []TaskID{predID}},
		{"IN-6_a_full_title_after_the_trigger_word", "Needs feat(tui): skeleton.", []TaskID{predID}},
		{"IN-6_a_single_word_in_parens_is_no_title", "Needs the editable fields (attachments) on main.", nil},
		{"IN-6_a_single_word_phrase_is_no_title", "after attachments are stored", nil},
		{"IN-6_the_id_still_names_a_single_word_title", "after fanin-500 is merged", []TaskID{"fanin-500"}},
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
