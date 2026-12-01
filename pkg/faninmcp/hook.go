package faninmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
)

// HookEvent is the agent hook a worker-hook call comes from.
type HookEvent string

// The hook events: every tool call, the end of a turn and the end of the session (SCENARIOS AW-21, AW-22).
const (
	HookTool HookEvent = "tool"
	HookStop HookEvent = "stop"
	HookEnd  HookEvent = "end"
)

// HookEvents lists every HookEvent.
var HookEvents = []HookEvent{HookTool, HookStop, HookEnd}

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
}

// HookAnswer is the daemon's answer to a Hook; Block refuses a stop with Reason.
type HookAnswer struct {
	Block  bool   `json:"block"`
	Reason string `json:"reason,omitempty"`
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
