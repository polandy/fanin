package faninmcp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
)

// HookEvent is the agent hook a worker-hook call comes from.
type HookEvent string

// The hook events: every tool call, the end of a turn, the end of the session (SCENARIOS AW-21, AW-22), a Bash
// call about to run (guard), the start of the session (SCENARIOS GD-1 to GD-5), a permission prompt (PM-4) and a
// tool call about to run in a run that asks nobody (PM-20).
const (
	HookTool  HookEvent = "tool"
	HookStop  HookEvent = "stop"
	HookEnd   HookEvent = "end"
	HookGuard HookEvent = "guard"
	HookStart HookEvent = "start"
	// HookPermission is a permission prompt the worker is about to show.
	HookPermission HookEvent = "permission"
	// HookUnasked is a tool call about to run in a run in permission mode dontAsk, where claude calls no permission hook.
	HookUnasked HookEvent = "unasked"
)

// HookEvents lists every HookEvent.
var HookEvents = []HookEvent{HookTool, HookStop, HookEnd, HookGuard, HookStart, HookPermission, HookUnasked}

// HookDecisionBlock is Claude Code's Stop-hook decision that keeps the session going.
const HookDecisionBlock = "block"

// NoResultReason is what a refused stop tells the worker.
const NoResultReason = "fanin: this run has no result yet. Report it with the fanin_report tool (done_pr, pushed, " +
	"committed, issue, nothing or blocked) before you stop; without MCP, write result.json with `fanin report`."

// ErrHookInput is a hook's stdin that is no JSON object of Claude Code's hook shape.
var ErrHookInput = errors.New("faninmcp: unreadable hook input")

// HookPath is the daemon route that takes a run's Hook signal.
func HookPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/hook" }

// Hook is one signal of the worker's agent hooks.
type Hook struct {
	Event HookEvent `json:"event"`
	// Active is a stop that follows a refused one; it is never refused again.
	Active bool `json:"active,omitempty"`
	// Reason is why the session ended, as the agent names it.
	Reason string `json:"reason,omitempty"`
	// Command is the Bash command a guard event is about to run.
	Command string `json:"command,omitempty"`
	// Tool is the tool a permission event asks about; Input is its command, file path or directory, empty for a tool
	// without one.
	Tool  string `json:"tool,omitempty"`
	Input string `json:"input,omitempty"`
	// Cwd is the hook's working directory of a permission event; relative paths of a move form are taken from it.
	Cwd string `json:"cwd,omitempty"`
}

// HookAnswer is the daemon's answer to a Hook; Block refuses a stop with Reason, Deny refuses the guarded command or
// the permission with Reason, Allow approves the permission, and Context is what a start event or a passed guard event adds to the session.
// A permission answer with neither Allow nor Deny leaves the prompt to the worker's dialog.
type HookAnswer struct {
	Block   bool   `json:"block"`
	Allow   bool   `json:"allow,omitempty"`
	Deny    bool   `json:"deny,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Context string `json:"context,omitempty"`
}

// Hook event names and decision values of Claude Code's PreToolUse and SessionStart output.
const (
	HookNamePreTool      = "PreToolUse"
	HookNameSessionStart = "SessionStart"
	HookNamePermission   = "PermissionRequest"
	HookPermissionDeny   = "deny"
	HookPermissionAllow  = "allow"
	// HookBehaviorAllow and HookBehaviorDeny are the behaviors of a PermissionRequest decision.
	HookBehaviorAllow = "allow"
	HookBehaviorDeny  = "deny"
)

// HookDecisionOut is the decision a PermissionRequest hook prints.
type HookDecisionOut struct {
	Behavior string `json:"behavior"`
	Message  string `json:"message,omitempty"`
}

// HookSpecific is the hookSpecificOutput a guard or start event prints.
type HookSpecific struct {
	HookEventName            string           `json:"hookEventName"`
	PermissionDecision       string           `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string           `json:"permissionDecisionReason,omitempty"`
	AdditionalContext        string           `json:"additionalContext,omitempty"`
	Decision                 *HookDecisionOut `json:"decision,omitempty"`
}

// HookSpecificOutput wraps HookSpecific as Claude Code reads it.
type HookSpecificOutput struct {
	Specific HookSpecific `json:"hookSpecificOutput"`
}

// Output is what the hook command prints for answer a of event, empty when the hook says nothing.
func (a HookAnswer) Output(event HookEvent) HookSpecificOutput {
	switch {
	case event == HookGuard && a.Deny:
		return HookSpecificOutput{HookSpecific{HookEventName: HookNamePreTool, PermissionDecision: HookPermissionDeny,
			PermissionDecisionReason: a.Reason}}
	case event == HookGuard && a.Context != "":
		return HookSpecificOutput{HookSpecific{HookEventName: HookNamePreTool, AdditionalContext: a.Context}}
	case event == HookUnasked && a.Allow:
		return HookSpecificOutput{HookSpecific{HookEventName: HookNamePreTool, PermissionDecision: HookPermissionAllow}}
	case event == HookUnasked && a.Deny:
		return HookSpecificOutput{HookSpecific{HookEventName: HookNamePreTool, PermissionDecision: HookPermissionDeny,
			PermissionDecisionReason: a.Reason}}
	case event == HookPermission && a.Allow:
		return HookSpecificOutput{HookSpecific{HookEventName: HookNamePermission,
			Decision: &HookDecisionOut{Behavior: HookBehaviorAllow}}}
	case event == HookPermission && a.Deny:
		return HookSpecificOutput{HookSpecific{HookEventName: HookNamePermission,
			Decision: &HookDecisionOut{Behavior: HookBehaviorDeny, Message: a.Reason}}}
	case event == HookStart && a.Context != "":
		return HookSpecificOutput{HookSpecific{HookEventName: HookNameSessionStart, AdditionalContext: a.Context}}
	}
	return HookSpecificOutput{}
}

// HookDecision is what a Stop hook prints to keep the session going.
type HookDecision struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

// hookInput is the part of Claude Code's hook JSON that fanin reads; other fields are ignored.
type hookInput struct {
	StopHookActive bool   `json:"stop_hook_active"`
	Reason         string `json:"reason"`
	Cwd            string `json:"cwd"`
	ToolName       string `json:"tool_name"`
	ToolInput      struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
	} `json:"tool_input"`
}

// ParseHookInput reads the JSON Claude Code gives a hook command into the Hook for event.
func ParseHookInput(event HookEvent, data []byte) (Hook, error) {
	if !slices.Contains(HookEvents, event) {
		return Hook{}, fmt.Errorf("%w: event %q, want one of %v", ErrHookInput, event, HookEvents)
	}
	var in hookInput
	if err := json.Unmarshal(data, &in); err != nil {
		return Hook{}, fmt.Errorf("%w: %w; run worker-hook only as a Claude Code hook command", ErrHookInput, err)
	}
	h := Hook{Event: event}
	switch event {
	case HookStop:
		h.Active = in.StopHookActive
	case HookEnd:
		h.Reason = in.Reason
	case HookGuard:
		h.Command = in.ToolInput.Command
	case HookPermission, HookUnasked:
		h.Tool, h.Cwd = in.ToolName, in.Cwd
		h.Input = cmp.Or(in.ToolInput.Command, in.ToolInput.FilePath, in.ToolInput.Path)
	}
	return h, nil
}

// Hook sends one hook signal and returns the daemon's answer.
func (c *Client) Hook(ctx context.Context, h Hook) (HookAnswer, error) {
	var a HookAnswer
	if err := c.post(ctx, HookPath(c.run), h, &a); err != nil {
		return HookAnswer{}, err
	}
	return a, nil
}
