package hc

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/runtime"
)

type terminalParams struct {
	Terminal string `json:"terminal"`
}

// sendParams is terminal.send; Force is set by Type only.
type sendParams struct {
	Terminal string `json:"terminal"`
	Text     string `json:"text"`
	Force    bool   `json:"force,omitempty"`
}

type keysParams struct {
	Terminal string   `json:"terminal"`
	Keys     []string `json:"keys"`
}

// refusedPrompt are the hc kinds that say the terminal did not take a prompt (SCENARIOS SP-5, AW-13, HC-7).
var refusedPrompt = []string{kindBlocked, kindFinished, kindNotFound, kindCancelled, kindStatusMismatch}

// promptAttempts is how many times Prompt reads and sends before it gives up (HC-20).
const promptAttempts = 2

// refusedKey are the hc kinds that say the terminal did not take a key (SCENARIOS OA-3).
var refusedKey = []string{kindFinished, kindNotFound}

// Prompt sends text to the run's terminal, never with --force. hc wants a read of the screen before each send, so
// the read comes first; a send that fails without a verdict is retried once after a fresh read (HC-7, HC-8, HC-20).
func (r *Runtime) Prompt(ctx context.Context, h runtime.RunHandle, text string) error {
	return r.deliver(ctx, h, text, false)
}

// deliver is Prompt; read says the caller just read the screen, so the first send needs no read of its own.
func (r *Runtime) deliver(ctx context.Context, h runtime.RunHandle, text string, read bool) error {
	var last error
	for attempt := 0; attempt < promptAttempts; attempt++ {
		if !read || attempt > 0 {
			if _, err := r.readScreen(ctx, h.Pane, InputLines); err != nil {
				return r.promptFailed(h, err)
			}
		}
		err := r.call(ctx, methodSend, sendParams{Terminal: h.Pane, Text: text}, nil)
		if err == nil {
			r.notePrompt(h)
			return nil
		}
		if k := hcKind(err); slices.Contains(refusedPrompt, k) {
			return r.promptRefused(h, k, err)
		}
		last = err
	}
	return fmt.Errorf("%w: prompt to %s (terminal %s) failed twice after reading the screen; check the terminal: %w",
		runtime.ErrUnreachable, h.Agent, h.Pane, last)
}

// promptRefused wraps hc's refusal kind; a terminal that is not found is also ErrTerminalGone (HC-21).
func (r *Runtime) promptRefused(h runtime.RunHandle, kind string, err error) error {
	if kind == kindNotFound {
		return fmt.Errorf("%w: %w: hc has no terminal %s of %s; continue the run in a new worker: %w",
			runtime.ErrPromptRefused, runtime.ErrTerminalGone, h.Pane, h.Agent, err)
	}
	return fmt.Errorf("%w: hc refused the prompt to %s (terminal %s) as %s: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, kind, err)
}

// promptFailed classifies a failed read before a send.
func (r *Runtime) promptFailed(h runtime.RunHandle, err error) error {
	if k := hcKind(err); k == kindNotFound {
		return r.promptRefused(h, k, err)
	}
	return fmt.Errorf("%w: prompt to %s (terminal %s) not sent, the screen is unreadable: %w",
		runtime.ErrUnreachable, h.Agent, h.Pane, err)
}

// Press sends key to the run's terminal, as fanin input like a prompt; hc lets keys through to a dialog (OA-1, OA-3).
func (r *Runtime) Press(ctx context.Context, h runtime.RunHandle, key string) error {
	if err := r.call(ctx, methodKeys, keysParams{Terminal: h.Pane, Keys: []string{key}}, nil); err != nil {
		switch k := hcKind(err); {
		case slices.Contains(refusedKey, k):
			return fmt.Errorf("%w: hc refused key %s to %s (terminal %s) as %s: %w", runtime.ErrPromptRefused, key, h.Agent, h.Pane, k, err)
		case k == kindInvalidParams:
			return fmt.Errorf("%w: hc refused key %q to %s (terminal %s); send an option number or %s: %w",
				runtime.ErrInvalidSpec, key, h.Agent, h.Pane, KeyEnter, err)
		}
		return fmt.Errorf("%w: key %s to %s (terminal %s) failed: %w", runtime.ErrUnreachable, key, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return nil
}

// Type submits text into the run's open dialog text field with a forced send, the only one (OA-21).
func (r *Runtime) Type(ctx context.Context, h runtime.RunHandle, text string) error {
	if err := r.call(ctx, methodSend, sendParams{Terminal: h.Pane, Text: text, Force: true}, nil); err != nil {
		if k := hcKind(err); slices.Contains(refusedKey, k) {
			return fmt.Errorf("%w: hc refused the text to %s (terminal %s) as %s: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, k, err)
		}
		return fmt.Errorf("%w: text to %s (terminal %s) failed; read the screen before typing again: %w",
			runtime.ErrUnreachable, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return nil
}

// terminal is what terminal.get says about one terminal.
type terminal struct {
	Address string            `json:"address"`
	State   string            `json:"state"`
	Labels  map[string]string `json:"labels"`
}

// get asks hc about the terminal at target, an address or a name.
func (r *Runtime) get(ctx context.Context, target string) (terminal, error) {
	var t terminal
	if err := r.call(ctx, methodGet, terminalParams{Terminal: target}, &t); err != nil {
		return terminal{}, err
	}
	if t.State == "" {
		return terminal{}, fmt.Errorf("%w: hc %s %s names no state", runtime.ErrOddAnswer, methodGet, target)
	}
	return t, nil
}

// Stop kills and removes the run's own terminal; one without the run's label is never touched (FP-7, MG-7).
func (r *Runtime) Stop(ctx context.Context, h runtime.RunHandle) error {
	if h.Pane == "" {
		return fmt.Errorf("%w: RunHandle.Pane is empty for agent %q; stop its terminal by hand", runtime.ErrInvalidSpec, h.Agent)
	}
	t, err := r.get(ctx, h.Pane)
	if hcKind(err) == kindNotFound {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot stop terminal %s of %s: %w", h.Pane, h.Agent, err)
	}
	if run := t.Labels[LabelRun]; run != string(h.RunID) {
		return fmt.Errorf("terminal %s carries %s=%q, not run %s; left untouched", h.Pane, LabelRun, run, h.RunID)
	}
	if t.State != StateFinished {
		if err := r.call(ctx, methodKill, terminalParams{Terminal: h.Pane}, nil); hcKind(err) == kindNotFound {
			return nil
		} else if err != nil {
			return fmt.Errorf("cannot kill terminal %s of %s: %w", h.Pane, h.Agent, err)
		}
	}
	if err := r.call(ctx, methodRemove, terminalParams{Terminal: h.Pane}, nil); err != nil && hcKind(err) != kindNotFound {
		return fmt.Errorf("cannot remove terminal %s of %s: %w", h.Pane, h.Agent, err)
	}
	r.forget(h)
	return nil
}
