package guard

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/polandy/fanin/internal/model"
)

type fakeStacks struct {
	st  model.RunStack
	err error
}

func (f fakeStacks) RunStack(context.Context, model.RunID) (model.RunStack, bool, error) {
	return f.st, f.st.On != "", f.err
}

// see SCENARIOS CH-84
func TestStackedRunOpensNoPR(t *testing.T) {
	active := model.RunStack{On: "a0", PR: 42}
	landed := active
	landed.Ended = model.StackLanded
	const create = "gh pr create --base main --fill"
	cases := []struct {
		name, command string
		stacks        Stacks
		deny          bool
	}{
		{"CH-84_a_stacked_run_is_refused", create, fakeStacks{st: active}, true},
		{"CH-84_in_a_chain_of_commands_too", "cd x && GH_PAGER=cat gh pr create", fakeStacks{st: active}, true},
		{"CH-84_with_a_flag_before_it", "/usr/bin/gh --help pr create", fakeStacks{st: active}, true},
		{"CH-84_another_gh_command_passes", "gh pr view 42", fakeStacks{st: active}, false},
		{"CH-84_a_landed_run_may_open_it", create, fakeStacks{st: landed}, false},
		{"CH-84_a_run_without_a_stack_may_open_it", create, fakeStacks{}, false},
		{"CH-84_without_a_reader_nothing_is_refused", create, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			r.svc.d.Stacks = c.stacks
			ans, err := r.svc.Command(t.Context(), testRun, testToken, c.command)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(ans.Reason, "PR #42 of task a0"); got != c.deny {
				t.Errorf("answer = %+v, want denied %v", ans, c.deny)
			}
		})
	}
	t.Run("CH-84_an_unreadable_stack_is_an_error", func(t *testing.T) {
		r := newRig(t)
		r.svc.d.Stacks = fakeStacks{err: errors.New("disk full")}
		if _, err := r.svc.Command(t.Context(), testRun, testToken, create); err == nil {
			t.Error("Command = nil, want an error")
		}
	})
}
