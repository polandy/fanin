package faninmcp

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestParseHookInput(t *testing.T) {
	cases := []struct {
		name  string
		event HookEvent
		input string
		want  Hook
		err   error
	}{
		{"AW-21_tool_call", HookTool, `{"hook_event_name":"PreToolUse","tool_name":"Bash"}`, Hook{Event: HookTool}, nil},
		{"AW-22_first_stop", HookStop, `{"hook_event_name":"Stop","stop_hook_active":false}`, Hook{Event: HookStop}, nil},
		{"AW-22_stop_after_a_refusal", HookStop, `{"stop_hook_active":true}`, Hook{Event: HookStop, Active: true}, nil},
		{"AW-22_session_end", HookEnd, `{"hook_event_name":"SessionEnd","reason":"other"}`,
			Hook{Event: HookEnd, Reason: "other"}, nil},
		{"AW-22_stop_ignores_the_reason", HookStop, `{"reason":"other"}`, Hook{Event: HookStop}, nil},
		{"unknown_event", "pre", `{}`, Hook{}, ErrHookInput},
		{"no_json", HookTool, `nope`, Hook{}, ErrHookInput},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseHookInput(tc.event, []byte(tc.input))
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("hook (-want +got):\n%s", diff)
			}
		})
	}
}
