package model

import "testing"

// foreignPaused is the state of a paused task of another project in the words of a wait on it.
const foreignPaused = "it is paused"

// see SCENARIOS LD-22: a host_idle carries its attrs; an unknown state or kind is refused.
func TestLD22HostIdleAttrs(t *testing.T) {
	good := Attrs{AttrHost: "far", AttrHostIdleState: string(HostIdle), AttrFree: "3", AttrWaiting: "0",
		AttrKind: string(WaitReady), AttrIdleSince: "2027-01-15T08:00:00Z"}
	if err := good.Validate(EventHostIdle); err != nil {
		t.Errorf("Validate = %v, want nil", err)
	}
	for key, value := range map[string]string{AttrHostIdleState: "asleep", AttrKind: "drowsy", AttrFree: "many"} {
		t.Run(key, func(t *testing.T) {
			if err := good.With(key, value).Validate(EventHostIdle); err == nil {
				t.Errorf("Validate took %s=%s", key, value)
			}
		})
	}
	if !EventHostIdle.Daemon() || EventHostIdle.Class() != EventClassState {
		t.Error("host_idle is no daemon state event")
	}
}

// see SCENARIOS LD-22: RootClause is the root's part of a wait's own text.
func TestLD22RootClause(t *testing.T) {
	cases := []struct {
		name string
		w    Waiting
		want string
		ok   bool
	}{
		{"in the project", rootWaiting(Task{}, "t-1", WaitInput{Open: map[TaskID]Task{"t-1": {State: TaskGating}}}),
			"is in the gate", true},
		{"another project", foreignWaiting("b-1", ForeignTask{Project: "b", State: TaskPaused}, nil),
			foreignPaused, true},
		{"a start", startWaiting("t-1", ""), "", false},
		{"no root", Waiting{Kind: WaitHold, Text: "held"}, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got, ok := c.w.RootClause(); got != c.want || ok != c.ok {
				t.Errorf("RootClause = %q, %v; want %q, %v", got, ok, c.want, c.ok)
			}
		})
	}
}
