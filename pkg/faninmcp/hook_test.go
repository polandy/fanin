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

func TestPermissionHook(t *testing.T) {
	t.Run("PM-6_input_carries_the_tool_and_its_command_or_path", func(t *testing.T) {
		for _, tc := range []struct{ name, in, tool, input string }{
			{"bash", `{"tool_name":"Bash","tool_input":{"command":"rm -rf x"}}`, "Bash", "rm -rf x"},
			{"edit", `{"tool_name":"Edit","tool_input":{"file_path":"/w/a.go"}}`, "Edit", "/w/a.go"},
			{"glob", `{"tool_name":"Glob","tool_input":{"pattern":"**/*.go","path":"/w"}}`, "Glob", "/w"},
			{"mcp", `{"tool_name":"mcp__x__y","tool_input":{"a":1}}`, "mcp__x__y", ""},
		} {
			h, err := ParseHookInput(HookPermission, []byte(tc.in))
			if err != nil || h.Event != HookPermission || h.Tool != tc.tool || h.Input != tc.input {
				t.Errorf("%s: ParseHookInput = %+v, %v; want tool %q input %q", tc.name, h, err, tc.tool, tc.input)
			}
		}
	})
	t.Run("PM-12_permission_input_carries_the_hook_directory", func(t *testing.T) {
		h, err := ParseHookInput(HookPermission, []byte(`{"cwd":"/srv/wt","tool_name":"Bash","tool_input":{"command":"rm a"}}`))
		if err != nil || h.Cwd != "/srv/wt" {
			t.Errorf("ParseHookInput = %+v, %v; want cwd /srv/wt", h, err)
		}
	})
	t.Run("PM-6_allow_prints_a_permission_request_decision", func(t *testing.T) {
		got := HookAnswer{Allow: true}.Output(HookPermission).Specific
		if got.HookEventName != HookNamePermission || got.Decision == nil || got.Decision.Behavior != HookBehaviorAllow {
			t.Errorf("output = %+v, want an allow decision", got)
		}
	})
	t.Run("PM-6_deny_prints_the_reason", func(t *testing.T) {
		got := HookAnswer{Deny: true, Reason: "no"}.Output(HookPermission).Specific
		if got.Decision == nil || got.Decision.Behavior != HookBehaviorDeny || got.Decision.Message != "no" {
			t.Errorf("output = %+v, want a deny decision with the reason", got)
		}
	})
	t.Run("PM-6_no_verdict_prints_nothing_so_the_dialog_stays", func(t *testing.T) {
		if got := (HookAnswer{}).Output(HookPermission); got != (HookSpecificOutput{}) {
			t.Errorf("output = %+v, want none", got)
		}
	})
}

func TestUnaskedHookPM20(t *testing.T) {
	t.Run("PM-20_input_carries_the_tool_its_command_and_the_directory", func(t *testing.T) {
		h, err := ParseHookInput(HookUnasked, []byte(`{"cwd":"/srv/wt","tool_name":"Bash","tool_input":{"command":"rm a"}}`))
		if err != nil || h.Event != HookUnasked || h.Tool != "Bash" || h.Input != "rm a" || h.Cwd != "/srv/wt" {
			t.Errorf("ParseHookInput = %+v, %v; want tool, command and cwd", h, err)
		}
	})
	t.Run("PM-20_allow_prints_a_pre_tool_use_allow", func(t *testing.T) {
		got := HookAnswer{Allow: true}.Output(HookUnasked).Specific
		want := HookSpecific{HookEventName: HookNamePreTool, PermissionDecision: HookPermissionAllow}
		if got != want {
			t.Errorf("output = %+v, want %+v", got, want)
		}
	})
	t.Run("PM-20_deny_prints_a_pre_tool_use_deny_with_the_reason", func(t *testing.T) {
		got := HookAnswer{Deny: true, Reason: "no"}.Output(HookUnasked).Specific
		want := HookSpecific{HookEventName: HookNamePreTool, PermissionDecision: HookPermissionDeny,
			PermissionDecisionReason: "no"}
		if got != want {
			t.Errorf("output = %+v, want %+v", got, want)
		}
	})
	t.Run("PM-20_no_verdict_prints_nothing_so_claude_decides", func(t *testing.T) {
		if got := (HookAnswer{}).Output(HookUnasked); got != (HookSpecificOutput{}) {
			t.Errorf("output = %+v, want none", got)
		}
	})
}
