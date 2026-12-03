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

func TestHookAnswerOutput(t *testing.T) {
	t.Run("GD-1_denied_guard_prints_a_pretooluse_denial", func(t *testing.T) {
		got := HookAnswer{Deny: true, Reason: "red"}.Output(HookGuard).Specific
		want := HookSpecific{HookEventName: HookNamePreTool, PermissionDecision: HookPermissionDeny, PermissionDecisionReason: "red"}
		if got != want {
			t.Errorf("output = %+v, want %+v", got, want)
		}
	})
	t.Run("GD-5_start_context_prints_additional_context", func(t *testing.T) {
		got := HookAnswer{Context: "c"}.Output(HookStart).Specific
		if got.HookEventName != HookNameSessionStart || got.AdditionalContext != "c" {
			t.Errorf("output = %+v, want the session-start context", got)
		}
	})
	t.Run("GD-1_allowed_guard_prints_nothing", func(t *testing.T) {
		if got := (HookAnswer{}).Output(HookGuard); got != (HookSpecificOutput{}) {
			t.Errorf("output = %+v, want none", got)
		}
	})
	t.Run("GD-1_guard_input_carries_the_bash_command", func(t *testing.T) {
		h, err := ParseHookInput(HookGuard, []byte(`{"tool_name":"Bash","tool_input":{"command":"git push"}}`))
		if err != nil || h.Command != "git push" {
			t.Errorf("ParseHookInput = %+v, %v, want the command", h, err)
		}
	})
}
