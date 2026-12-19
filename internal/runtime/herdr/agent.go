package herdr

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/polandy/fanin/internal/runtime"
)

// agentState is what herdr says about one agent.
type agentState struct {
	Status string
	Pane   string
}

// agentState asks herdr about agent; StatusGone when herdr no longer lists it, ErrStatusUnknown when herdr cannot say.
func (r *Runtime) agentState(ctx context.Context, host, agent string) (agentState, error) {
	out, getErr := r.herdr(ctx, host, "agent", "get", agent)
	if getErr == nil {
		var got struct {
			Result struct {
				Agent struct {
					AgentStatus string `json:"agent_status"`
					PaneID      string `json:"pane_id"`
				} `json:"agent"`
			} `json:"result"`
		}
		if err := decode(out, &got); err == nil && got.Result.Agent.AgentStatus != "" {
			return agentState{Status: got.Result.Agent.AgentStatus, Pane: got.Result.Agent.PaneID}, nil
		}
		getErr = fmt.Errorf("%w: herdr agent get %s: %s", runtime.ErrOddAnswer, agent, tail(out))
	}
	out, err := r.herdr(ctx, host, "agent", "list")
	if err != nil {
		return agentState{}, unknown(agent, err)
	}
	var list struct {
		Result struct {
			Agents *[]struct {
				Name string `json:"name"`
			} `json:"agents"`
		} `json:"result"`
	}
	if err := decode(out, &list); err != nil {
		return agentState{}, unknown(agent, err)
	}
	if list.Result.Agents == nil {
		return agentState{}, unknown(agent, fmt.Errorf("%w: no agents in %s", runtime.ErrOddAnswer, tail(out)))
	}
	for _, a := range *list.Result.Agents {
		if a.Name == agent {
			return agentState{}, unknown(agent, fmt.Errorf("listed, but agent get failed: %w", getErr))
		}
	}
	return agentState{Status: StatusGone}, nil
}

func unknown(agent string, err error) error {
	return fmt.Errorf("%w: status of %s unknown, no second worker started; check herdr: %w",
		runtime.ErrStatusUnknown, agent, err)
}

// readPane returns the last lines of pane's text.
func (r *Runtime) readPane(ctx context.Context, host, pane string, lines int) (string, error) {
	out, err := r.herdr(ctx, host, "pane", "read", pane, "--lines", fmt.Sprint(lines))
	if err != nil {
		return "", fmt.Errorf("cannot read pane %s: %w", pane, err)
	}
	return string(out), nil
}

// Prompt sends text to the run's agent; a refusal is an error at once, never retried (SCENARIOS SP-5, AW-13). The
// sent text must then leave the input box (SP-30).
func (r *Runtime) Prompt(ctx context.Context, h runtime.RunHandle, text string) error {
	if err := r.paste(ctx, h, text); err != nil {
		return err
	}
	return r.confirm(ctx, h)
}

// paste hands text to the agent's input box without checking that it left it.
func (r *Runtime) paste(ctx context.Context, h runtime.RunHandle, text string) error {
	if _, err := r.herdr(ctx, h.Host, "agent", "prompt", h.Agent, text); err != nil {
		return fmt.Errorf("%w: prompt to %s (pane %s) failed: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, err)
	}
	r.noteSent(h, text)
	r.notePrompt(h)
	return nil
}

// Press sends key to the run's agent, as fanin input like a prompt; a refusal is an error at once (SCENARIOS OA-1, OA-3).
func (r *Runtime) Press(ctx context.Context, h runtime.RunHandle, key string) error {
	if _, err := r.herdr(ctx, h.Host, "agent", "send-keys", h.Agent, key); err != nil {
		return fmt.Errorf("%w: key %s to %s (pane %s) failed: %w", runtime.ErrPromptRefused, key, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return nil
}

// Type writes text into the run's pane and presses Enter: `agent prompt` refuses a blocked agent (SCENARIOS OA-21).
func (r *Runtime) Type(ctx context.Context, h runtime.RunHandle, text string) error {
	if h.Pane == "" {
		return fmt.Errorf("%w: RunHandle.Pane is empty for agent %q; type the answer in its pane by hand",
			runtime.ErrInvalidSpec, h.Agent)
	}
	if _, err := r.herdr(ctx, h.Host, "pane", "send-text", h.Pane, text); err != nil {
		return fmt.Errorf("%w: text to %s (pane %s) failed: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return r.enter(ctx, h)
}

// enter presses Enter in the agent's input box.
func (r *Runtime) enter(ctx context.Context, h runtime.RunHandle) error {
	if _, err := r.herdr(ctx, h.Host, "agent", "send-keys", h.Agent, KeyEnter); err != nil {
		return fmt.Errorf("%w: Enter to %s (pane %s) failed: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return nil
}

func promptKey(h runtime.RunHandle) string { return h.Host + promptKeySep + h.Agent }

const promptKeySep = "/"

// notePrompt records that fanin just sent input to h's agent.
func (r *Runtime) notePrompt(h runtime.RunHandle) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.prompted[promptKey(h)] = r.clock.Now()
	r.inputs[promptKey(h)]++
}

// noteSent records text as the last text fanin pasted into h's agent.
func (r *Runtime) noteSent(h runtime.RunHandle, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent[promptKey(h)] = text
	r.pastes[promptKey(h)]++
	r.pastedAt[promptKey(h)] = r.clock.Now()
}

// pasted is how many texts fanin has pasted into h's agent and when the last one went out.
func (r *Runtime) pasted(h runtime.RunHandle) (int, time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pastes[promptKey(h)], r.pastedAt[promptKey(h)]
}

// lastSent is the text fanin last pasted into h's agent, or "" when none since fanind started.
func (r *Runtime) lastSent(h runtime.RunHandle) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sent[promptKey(h)]
}

// inputCount is how many inputs fanin has sent h's agent.
func (r *Runtime) inputCount(h runtime.RunHandle) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.inputs[promptKey(h)]
}

// promptedSince reports whether fanin sent h's agent input at or after t.
func (r *Runtime) promptedSince(h runtime.RunHandle, t time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	at, ok := r.prompted[promptKey(h)]
	return ok && !at.Before(t)
}

// Stop closes the run's pane, never its tab: the tab may hold other panes (SCENARIOS FP-7, MG-7). A gone agent, or
// one no longer in that pane, counts as closed; an unknown status is an error, so the close is retried (WD-23). A
// failed close of an agent herdr no longer lists is nil: the pane is gone already (SCENARIOS SW-11).
func (r *Runtime) Stop(ctx context.Context, h runtime.RunHandle) error {
	if h.Pane == "" {
		return noPane(h)
	}
	st, err := r.agentState(ctx, h.Host, h.Agent)
	if err != nil {
		return err
	}
	if st.Status == StatusGone || st.Pane != h.Pane {
		return nil
	}
	return r.closePane(ctx, h)
}

// noPane is the error for a handle without a pane to close.
func noPane(h runtime.RunHandle) error {
	return fmt.Errorf("%w: RunHandle.Pane is empty for agent %q; close its pane by hand", runtime.ErrInvalidSpec, h.Agent)
}

// closePane closes the run's pane without asking herdr for the agent first.
func (r *Runtime) closePane(ctx context.Context, h runtime.RunHandle) error {
	if h.Pane == "" {
		return noPane(h)
	}
	_, err := r.herdr(ctx, h.Host, "pane", "close", h.Pane)
	if err == nil {
		return nil
	}
	var exit *runtime.ExitError
	if !errors.As(err, &exit) {
		return fmt.Errorf("cannot close pane %s of %s: %w", h.Pane, h.Agent, err)
	}
	if st, stErr := r.agentState(ctx, h.Host, h.Agent); stErr == nil && st.Status == StatusGone {
		return nil
	}
	return fmt.Errorf("cannot close pane %s of %s: %w", h.Pane, h.Agent, err)
}

// Screen reads the run's pane with the observe probe's read; nothing is kept (SCENARIOS AC-20).
func (r *Runtime) Screen(ctx context.Context, h runtime.RunHandle) (string, error) {
	if h.Pane == "" {
		return "", fmt.Errorf("%w: RunHandle.Pane is empty for agent %q; the run has no pane to read", runtime.ErrInvalidSpec, h.Agent)
	}
	return r.readPane(ctx, h.Host, h.Pane, PaneLines)
}
