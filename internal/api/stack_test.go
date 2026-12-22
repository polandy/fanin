package api

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
)

// see SCENARIOS CH-89
func TestStackIsVisible(t *testing.T) {
	st := model.RunStack{TaskID: "a2", On: "a1", PR: 42, Synced: "abc1234def", Head: "abc1234def"}
	behind := st
	behind.Head = "fff0000"
	for name, c := range map[string]struct {
		st   model.RunStack
		text string
	}{
		"CH-89_in_sync": {st, "stacked on a1, in sync with abc1234"},
		"CH-89_behind":  {behind, "behind a1"},
	} {
		t.Run(name, func(t *testing.T) {
			got := stackOf(snapFacts{stacks: map[model.TaskID]model.RunStack{"a2": c.st}}, "a2")
			want := &wire.Stack{On: "a1", PR: 42, Synced: c.st.Synced, Behind: c.st.Behind(), Text: c.text}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("snapshot (-want +got):\n%s", diff)
			}
			for _, run := range []model.RunState{model.RunWorking, model.RunReported} {
				why := WhyOf(WhyInput{Task: model.Task{ID: "a2", State: model.TaskRunning}, Stack: &c.st,
					Runs: []model.Run{{ID: "a2-run-1", State: run}}})
				if !strings.Contains(why.Sentence, c.text) || why.Code == WhyNoDriver {
					t.Errorf("why with a %s run = %+v, want %q", run, why, c.text)
				}
			}
		})
	}
	t.Run("CH-89_a_task_without_a_stack_shows_none", func(t *testing.T) {
		if got := stackOf(snapFacts{}, "a2"); got != nil {
			t.Errorf("stack = %+v, want none", got)
		}
	})
}
