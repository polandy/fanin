package hc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/screen"
)

// refusedPrompt are the hc kinds that say the terminal did not take a prompt (SCENARIOS SP-5, AW-13, HC-7).
var refusedPrompt = []string{kindBlocked, kindFinished, kindNotFound, kindCancelled, kindStatusMismatch}

// promptAttempts is how many times Prompt reads and sends before it gives up (HC-20).
const promptAttempts = 2

// refusedKey are the hc kinds that say the terminal did not take a key (SCENARIOS OA-3).
var refusedKey = []string{kindFinished, kindNotFound}

// Prompt sends text to the run's terminal, never with --force. hc wants a read of the screen before each send, so
// the read comes first; a send that fails without a verdict is retried once after a fresh read (HC-7, HC-8, HC-20).
// The sent text must then leave the input box (HC-22).
func (r *Runtime) Prompt(ctx context.Context, h runtime.RunHandle, text string) error {
	out, err := r.deliver(ctx, h, text, false)
	if err != nil {
		return err
	}
	return r.confirm(ctx, h, out, text)
}

// deliver sends text and returns hc's answer; read says the caller just read the screen, so the first send needs
// no read of its own.
func (r *Runtime) deliver(ctx context.Context, h runtime.RunHandle, text string, read bool) ([]byte, error) {
	var last error
	for attempt := 0; attempt < promptAttempts; attempt++ {
		if !read || attempt > 0 {
			if _, err := r.readScreen(ctx, h.Pane, InputLines); err != nil {
				return nil, r.promptFailed(h, err)
			}
		}
		out, err := r.hc(ctx, "send", "--json", h.Pane, text)
		if err == nil {
			r.noteSent(h, text)
			r.notePrompt(h)
			return out, nil
		}
		if k := hcKind(err); slices.Contains(refusedPrompt, k) {
			return nil, r.promptRefused(h, k, err)
		}
		last = err
	}
	return nil, fmt.Errorf("%w: prompt to %s (terminal %s) failed twice after reading the screen; check the terminal: %w",
		runtime.ErrUnreachable, h.Agent, h.Pane, last)
}

// confirm checks that the sent text left the input box; text still in it gets Enter only, up to UnsentEnters times,
// never a second send, and only once it is one whole paste (HC-22, HC-23, AW-63).
func (r *Runtime) confirm(ctx context.Context, h runtime.RunHandle, answer []byte, sent string) error {
	status := answerStatus(answer)
	for enters := 0; ; enters++ {
		if enters > 0 {
			if err := r.wait(ctx, r.cfg.WorkCheckInterval); err != nil {
				return err
			}
		}
		left, whole, err := r.inBox(ctx, h, sent)
		if err != nil || !left {
			return err
		}
		if enters == r.cfg.UnsentEnters {
			return unsubmitted(h, enters, whole, status)
		}
		if !whole {
			continue
		}
		out, err := r.press(ctx, h, KeyEnter)
		if err != nil {
			return err
		}
		if s := answerStatus(out); s != "" {
			status = s
		}
	}
}

// inBox reads the input box after a send: left says sent is still in it, whole that it may take Enter.
func (r *Runtime) inBox(ctx context.Context, h runtime.RunHandle, sent string) (left, whole bool, err error) {
	text, err := r.readScreen(ctx, h.Pane, InputLines)
	if hcKind(err) == kindNotFound {
		return false, false, r.promptRefused(h, kindNotFound, err)
	}
	if err != nil {
		return false, false, fmt.Errorf("%w: prompt to %s of task %s sent, but the input box of terminal %s is "+
			"unreadable: %w", runtime.ErrNotSubmitted, h.Agent, h.TaskID, h.Pane, err)
	}
	return screen.Unsent(text, sent), screen.Collapsed(text, sent), nil
}

// unsubmitted is the error of a text still in the box after the last look: half a paste is ErrPasteBroken.
func unsubmitted(h runtime.RunHandle, looks int, whole bool, status string) error {
	if !whole {
		return fmt.Errorf("%w: only part of the prompt to %s of task %s stood in the input box of terminal %s after "+
			"%d looks; no Enter on half a prompt, look at the terminal", runtime.ErrPasteBroken, h.Agent, h.TaskID,
			h.Pane, looks+1)
	}
	return fmt.Errorf("%w: the prompt to %s of task %s stayed in the input box of terminal %s after %d Enters "+
		"(status %s); look at the terminal", runtime.ErrNotSubmitted, h.Agent, h.TaskID, h.Pane, looks, status)
}

// answerStatus is the status word of hc's answer to a send or a key, or statusUnreported.
func answerStatus(out []byte) string {
	var a struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(out, &a) != nil || a.Status == "" {
		return statusUnreported
	}
	return a.Status
}

// statusUnreported stands for the status of an hc answer that names none.
const statusUnreported = "unreported"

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
	_, err := r.press(ctx, h, key)
	return err
}

// press is Press returning hc's answer.
func (r *Runtime) press(ctx context.Context, h runtime.RunHandle, key string) ([]byte, error) {
	out, err := r.hc(ctx, "keys", "--json", h.Pane, key)
	if err != nil {
		switch k := hcKind(err); {
		case k == kindNotFound:
			return nil, r.promptRefused(h, k, err)
		case slices.Contains(refusedKey, k):
			return nil, fmt.Errorf("%w: hc refused key %s to %s (terminal %s) as %s: %w", runtime.ErrPromptRefused, key, h.Agent, h.Pane, k, err)
		case k == kindInvalidParams:
			return nil, fmt.Errorf("%w: hc refused key %q to %s (terminal %s); send an option number or %s: %w",
				runtime.ErrInvalidSpec, key, h.Agent, h.Pane, KeyEnter, err)
		}
		return nil, fmt.Errorf("%w: key %s to %s (terminal %s) failed: %w", runtime.ErrUnreachable, key, h.Agent, h.Pane, err)
	}
	r.notePrompt(h)
	return out, nil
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
	if machineOffline(err) {
		return terminal{}, fmt.Errorf("%w: hc cannot reach the machine of %s, so it may still run; check hc machine ls: %w",
			runtime.ErrStatusUnknown, target, err)
	}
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
