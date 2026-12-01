package hc

import (
	"context"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/runtime"
)

// refusedPrompt are the hc kinds that say the terminal did not take a prompt (SCENARIOS SP-5, AW-13, HC-7).
var refusedPrompt = []string{kindBlocked, kindFinished, kindNotFound, kindCancelled, kindStatusMismatch}

// refusedKey are the hc kinds that say the terminal did not take a key (SCENARIOS OA-3).
var refusedKey = []string{kindFinished, kindNotFound}

// Prompt sends text to the run's terminal, never with --force and never twice: a failed send may have arrived (HC-7, HC-8).
func (r *Runtime) Prompt(ctx context.Context, h runtime.RunHandle, text string) error {
	if _, err := r.hc(ctx, "send", "--json", h.Pane, text); err != nil {
		if k := hcKind(err); slices.Contains(refusedPrompt, k) {
			return fmt.Errorf("%w: hc refused the prompt to %s (terminal %s) as %s: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, k, err)
		}
		return fmt.Errorf("%w: prompt to %s (terminal %s) failed; read the screen before sending again: %w",
			runtime.ErrUnreachable, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return nil
}

// Press sends key to the run's terminal, as fanin input like a prompt; hc lets keys through to a dialog (OA-1, OA-3).
func (r *Runtime) Press(ctx context.Context, h runtime.RunHandle, key string) error {
	if _, err := r.hc(ctx, "keys", "--json", h.Pane, key); err != nil {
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

// Type submits text into the run's open dialog text field with `send --force`, the one forced send (OA-21).
func (r *Runtime) Type(ctx context.Context, h runtime.RunHandle, text string) error {
	if _, err := r.hc(ctx, "send", "--force", "--json", h.Pane, text); err != nil {
		if k := hcKind(err); slices.Contains(refusedKey, k) {
			return fmt.Errorf("%w: hc refused the text to %s (terminal %s) as %s: %w", runtime.ErrPromptRefused, h.Agent, h.Pane, k, err)
		}
		return fmt.Errorf("%w: text to %s (terminal %s) failed; read the screen before typing again: %w",
			runtime.ErrUnreachable, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return nil
}

// terminal is what `hc get` says about one terminal.
type terminal struct {
	Address string            `json:"address"`
	State   string            `json:"state"`
	Labels  map[string]string `json:"labels"`
}

// get asks hc about the terminal at target, an address or a name.
func (r *Runtime) get(ctx context.Context, target string) (terminal, error) {
	out, err := r.hc(ctx, "get", "--json", target)
	if err != nil {
		return terminal{}, err
	}
	var t terminal
	if err := decode(out, &t); err != nil {
		return terminal{}, fmt.Errorf("hc get %s: %w", target, err)
	}
	if t.State == "" {
		return terminal{}, fmt.Errorf("%w: hc get %s names no state: %s", runtime.ErrOddAnswer, target, tail(out))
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
		if _, err := r.hc(ctx, "kill", "--json", h.Pane); hcKind(err) == kindNotFound {
			return nil
		} else if err != nil {
			return fmt.Errorf("cannot kill terminal %s of %s: %w", h.Pane, h.Agent, err)
		}
	}
	if _, err := r.hc(ctx, "rm", "--json", h.Pane); err != nil && hcKind(err) != kindNotFound {
		return fmt.Errorf("cannot remove terminal %s of %s: %w", h.Pane, h.Agent, err)
	}
	r.forget(h)
	return nil
}
